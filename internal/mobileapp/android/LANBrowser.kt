package dev.mygo

import android.app.Activity
import android.app.Application
import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Build
import android.os.Bundle
import org.json.JSONArray
import org.json.JSONObject
import java.net.Inet4Address
import java.net.Inet6Address
import java.net.InetAddress
import java.util.ArrayDeque
import java.util.concurrent.Executors

internal class LANBrowser(private val context: Context) {
    private data class ResolvedDevice(
        val id: String,
        val name: String,
        val host: String,
        val ip: String,
        val ips: List<String>,
        val port: Int,
        val os: String,
        val channel: String,
        val rid: String,
        val announce: Boolean,
    ) {
        fun toJSON(): JSONObject {
            val ipsArray = JSONArray()
            for (addr in ips) {
                ipsArray.put(addr)
            }
            return JSONObject()
                .put("id", id)
                .put("name", name)
                .put("host", host)
                .put("ip", ip)
                .put("ips", ipsArray)
                .put("port", port)
                .put("os", os)
                .put("channel", channel)
                .put("rid", rid)
                .put("announce", announce)
        }
    }

    companion object {
        private const val SERVICE_TYPE = "_mypeless._tcp."
    }

    private val executor = Executors.newSingleThreadExecutor()
    private val nsdManager: NsdManager? by lazy {
        context.applicationContext.getSystemService(Context.NSD_SERVICE) as? NsdManager
    }

    private var running = false
    private var generation = 0
    private var discoveryListener: NsdManager.DiscoveryListener? = null
    private val devices = LinkedHashMap<String, ResolvedDevice>()
    private val infoCallbacks = HashMap<String, Any>()
    private val resolveQueue = ArrayDeque<NsdServiceInfo>()
    private val queuedKeys = HashSet<String>()
    private var resolving = false
    private var lastEmitted = ""
    private var lifecycleRegistered = false

    private val lifecycleCallbacks = object : Application.ActivityLifecycleCallbacks {
        override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) = Unit
        override fun onActivityStarted(activity: Activity) = Unit
        override fun onActivityResumed(activity: Activity) = Unit
        override fun onActivityPaused(activity: Activity) = Unit
        override fun onActivityStopped(activity: Activity) = Unit
        override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) = Unit
        override fun onActivityDestroyed(activity: Activity) {
            if (activity.isFinishing) {
                stop()
            }
        }
    }

    fun start() {
        registerLifecycleOnce()
        executor.execute {
            stopLocked()
            val manager = nsdManager ?: run {
                PluginHost.emit("remoteinput", "lanDevices", JSONArray())
                return@execute
            }
            running = true
            generation++
            val gen = generation
            lastEmitted = ""

            val listener = object : NsdManager.DiscoveryListener {
                override fun onDiscoveryStarted(regType: String) = Unit

                override fun onServiceFound(serviceInfo: NsdServiceInfo) {
                    executor.execute {
                        if (!running || gen != generation) return@execute
                        handleServiceFoundLocked(manager, serviceInfo, gen)
                    }
                }

                override fun onServiceLost(serviceInfo: NsdServiceInfo) {
                    executor.execute {
                        if (!running || gen != generation) return@execute
                        handleServiceLostLocked(manager, serviceInfo)
                    }
                }

                override fun onDiscoveryStopped(serviceType: String) = Unit

                override fun onStartDiscoveryFailed(serviceType: String, errorCode: Int) {
                    executor.execute {
                        if (gen == generation) {
                            stopLocked()
                        }
                    }
                }

                override fun onStopDiscoveryFailed(serviceType: String, errorCode: Int) {
                    executor.execute {
                        if (gen == generation) {
                            discoveryListener = null
                        }
                    }
                }
            }
            discoveryListener = listener
            runCatching {
                manager.discoverServices(SERVICE_TYPE, NsdManager.PROTOCOL_DNS_SD, listener)
            }.onFailure {
                discoveryListener = null
                running = false
            }
            emitDevicesLocked(force = true)
        }
    }

    fun stop() {
        executor.execute {
            stopLocked()
        }
    }

    private fun registerLifecycleOnce() {
        if (lifecycleRegistered) return
        val app = context.applicationContext as? Application ?: return
        lifecycleRegistered = true
        app.registerActivityLifecycleCallbacks(lifecycleCallbacks)
    }

    private fun stopLocked() {
        running = false
        generation++
        val manager = nsdManager
        discoveryListener?.let { listener ->
            if (manager != null) {
                runCatching { manager.stopServiceDiscovery(listener) }
            }
        }
        discoveryListener = null
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE && manager != null) {
            for (cb in infoCallbacks.values) {
                val typed = cb as? NsdManager.ServiceInfoCallback ?: continue
                runCatching { manager.unregisterServiceInfoCallback(typed) }
            }
        }
        infoCallbacks.clear()
        resolveQueue.clear()
        queuedKeys.clear()
        resolving = false
        devices.clear()
        lastEmitted = ""
    }

    private fun serviceKey(info: NsdServiceInfo): String {
        val name = info.serviceName.orEmpty().trim()
        val type = info.serviceType.orEmpty().trim()
        return "$name|$type"
    }

    private fun handleServiceFoundLocked(manager: NsdManager, serviceInfo: NsdServiceInfo, gen: Int) {
        val key = serviceKey(serviceInfo)
        if (key == "|") return
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            if (infoCallbacks.containsKey(key)) return
            val callback = object : NsdManager.ServiceInfoCallback {
                override fun onServiceInfoCallbackRegistrationFailed(errorCode: Int) {
                    if (gen == generation) {
                        infoCallbacks.remove(key)
                    }
                }

                override fun onServiceUpdated(updated: NsdServiceInfo) {
                    if (!running || gen != generation) return
                    upsertResolvedLocked(key, updated)
                }

                override fun onServiceLost() {
                    if (!running || gen != generation) return
                    infoCallbacks.remove(key)
                    if (devices.remove(key) != null) {
                        emitDevicesLocked(force = false)
                    }
                }

                override fun onServiceInfoCallbackUnregistered() = Unit
            }
            infoCallbacks[key] = callback
            runCatching {
                manager.registerServiceInfoCallback(serviceInfo, executor, callback)
            }.onFailure {
                infoCallbacks.remove(key)
            }
            return
        }

        if (queuedKeys.add(key)) {
            resolveQueue.addLast(serviceInfo)
        }
        drainResolveQueueLocked(manager, gen)
    }

    private fun handleServiceLostLocked(manager: NsdManager, serviceInfo: NsdServiceInfo) {
        val key = serviceKey(serviceInfo)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            val cb = infoCallbacks.remove(key) as? NsdManager.ServiceInfoCallback
            if (cb != null) {
                runCatching { manager.unregisterServiceInfoCallback(cb) }
            }
        }
        queuedKeys.remove(key)
        val iter = resolveQueue.iterator()
        while (iter.hasNext()) {
            if (serviceKey(iter.next()) == key) {
                iter.remove()
            }
        }
        if (devices.remove(key) != null) {
            emitDevicesLocked(force = false)
        }
    }

    @Suppress("DEPRECATION")
    private fun drainResolveQueueLocked(manager: NsdManager, gen: Int) {
        if (!running || gen != generation || resolving) return
        val next = resolveQueue.pollFirst() ?: return
        val key = serviceKey(next)
        queuedKeys.remove(key)
        resolving = true
        val listener = object : NsdManager.ResolveListener {
            override fun onResolveFailed(serviceInfo: NsdServiceInfo, errorCode: Int) {
                executor.execute {
                    if (gen != generation) return@execute
                    resolving = false
                    drainResolveQueueLocked(manager, gen)
                }
            }

            override fun onServiceResolved(resolved: NsdServiceInfo) {
                executor.execute {
                    if (gen != generation) return@execute
                    resolving = false
                    if (running) {
                        upsertResolvedLocked(key, resolved)
                    }
                    drainResolveQueueLocked(manager, gen)
                }
            }
        }
        runCatching {
            manager.resolveService(next, listener)
        }.onFailure {
            resolving = false
            drainResolveQueueLocked(manager, gen)
        }
    }

    private fun upsertResolvedLocked(key: String, info: NsdServiceInfo) {
        val port = info.port
        if (port !in 1..65535) return
        val ips = extractIPs(info)
        if (ips.isEmpty()) return

        val txt = HashMap<String, String>()
        info.attributes?.forEach { (rawKey, rawValue) ->
            val k = rawKey.trim().lowercase()
            if (k.isNotEmpty() && rawValue != null) {
                txt[k] = String(rawValue, Charsets.UTF_8).trim()
            }
        }
        val role = txt["role"].orEmpty().lowercase()
        if (role.isNotEmpty() && role != "desktop") {
            if (devices.remove(key) != null) {
                emitDevicesLocked(force = false)
            }
            return
        }

        val serviceName = info.serviceName.orEmpty().trim()
        val host = txt["host"]?.takeIf { it.isNotEmpty() } ?: serviceName
        val osRaw = txt["os"]?.lowercase()?.takeIf { it.isNotEmpty() } ?: "darwin"
        val channel = txt["ch"]?.takeIf { it.isNotEmpty() } ?: "stable"
        val rid = txt["rid"]?.lowercase().orEmpty()
        val announceRaw = txt["announce"]?.lowercase().orEmpty()
        val announce = announceRaw == "1" || announceRaw == "true"

        devices[key] = ResolvedDevice(
            id = key,
            name = serviceName,
            host = host,
            ip = ips[0],
            ips = ips,
            port = port,
            os = osRaw,
            channel = channel,
            rid = rid,
            announce = announce,
        )
        emitDevicesLocked(force = false)
    }

    private fun isExcludedV4(addr: Inet4Address): Boolean {
        val bytes = addr.address
        if (bytes.size != 4) return true
        val b0 = bytes[0].toInt() and 0xFF
        val b1 = bytes[1].toInt() and 0xFF
        // CGNAT 100.64.0.0/10 (RFC 6598)
        if (b0 == 100 && (b1 and 0xC0) == 64) return true
        // Benchmark 198.18.0.0/15 (RFC 2544)
        if (b0 == 198 && (b1 and 0xFE) == 18) return true
        return false
    }

    private fun extractIPs(info: NsdServiceInfo): List<String> {
        val rawAddresses: List<InetAddress> = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            info.hostAddresses
        } else {
            @Suppress("DEPRECATION")
            listOfNotNull(info.host)
        }
        val privateV4 = ArrayList<String>()
        val otherV4 = ArrayList<String>()
        val linkLocalV4 = ArrayList<String>()
        val v6 = ArrayList<String>()
        val seen = HashSet<String>()

        for (addr in rawAddresses) {
            if (addr.isAnyLocalAddress || addr.isLoopbackAddress || addr.isMulticastAddress) continue
            when (addr) {
                is Inet4Address -> {
                    if (isExcludedV4(addr)) continue
                    val text = addr.hostAddress?.trim().orEmpty()
                    if (text.isEmpty() || !seen.add(text)) continue
                    when {
                        addr.isSiteLocalAddress -> privateV4.add(text)
                        addr.isLinkLocalAddress -> linkLocalV4.add(text)
                        else -> otherV4.add(text)
                    }
                }
                is Inet6Address -> {
                    if (addr.isLinkLocalAddress) continue
                    val raw = addr.hostAddress?.trim().orEmpty()
                    val text = raw.substringBefore('%')
                    if (text.isEmpty() || !seen.add(text)) continue
                    v6.add(text)
                }
            }
        }
        return privateV4 + otherV4 + linkLocalV4 + v6
    }

    private fun emitDevicesLocked(force: Boolean) {
        val sorted = devices.values.sortedWith(compareBy<ResolvedDevice>({ it.host.lowercase() }, { it.id }))
        val array = JSONArray()
        for (dev in sorted) {
            array.put(dev.toJSON())
        }
        val encoded = array.toString()
        if (!force && encoded == lastEmitted) return
        lastEmitted = encoded
        PluginHost.emit("remoteinput", "lanDevices", array)
    }
}
