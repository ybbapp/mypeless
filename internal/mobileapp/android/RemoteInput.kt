package dev.mygo

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.app.Application
import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.pm.ActivityInfo
import android.content.pm.PackageManager
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Color
import android.graphics.Matrix
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioRecord
import android.media.AudioRecordingConfiguration
import android.media.ExifInterface
import android.media.MediaRecorder
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.os.VibrationEffect
import android.os.Vibrator
import android.provider.MediaStore
import android.provider.OpenableColumns
import android.provider.Settings
import android.system.Os
import android.util.Base64
import android.util.Log
import android.view.DragEvent
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.OrientationEventListener
import android.view.View
import android.view.Window
import android.view.WindowManager
import android.view.inputmethod.InputMethodManager
import android.webkit.MimeTypeMap
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.core.content.FileProvider
import androidx.core.util.Consumer
import androidx.core.view.WindowCompat
import org.json.JSONArray
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest
import java.util.UUID
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.TimeoutException
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.math.hypot

class RemoteInput : MyGoPlugin {
    companion object {
        private const val SERVICE_APPLY_WAIT_MS = 300L
        private val shareQueue = Executors.newSingleThreadExecutor()
        private val providerQueue = Executors.newSingleThreadExecutor()
        private val seenShares = java.util.WeakHashMap<Intent, Boolean>()
        private val MIC_RECOVERY_BACKOFF_MS = longArrayOf(250L, 750L, 1500L)
    }

    @Volatile private var recorder: AudioRecord? = null
    @Volatile private var wantRecording = false
    @Volatile private var clientSilenced = false
    @Volatile private var lastSilenced: Boolean? = null
    @Volatile private var lastRecoveryFailureAtMs = 0L
    @Volatile private var recoveryAttemptCount = 0
    @Volatile private var micClickElapsedMs = 0L
    @Volatile private var micTimingScenario = "cold"
    @Volatile private var micFirstPCMLogged = false
    @Volatile private var keepAlive = false
    @Volatile private var pendingServiceMic = false
    @Volatile private var volumeControlEnabled = false
    private val micStateLock = Any()
    private val mainHandler = Handler(Looper.getMainLooper())
    private var captureCallback: AudioManager.AudioRecordingCallback? = null
    private var micLifecycleRegistered = false
    private var askedNotifications = false
    private var systemBarDark: Boolean? = null
    private var systemBarColor: Int? = null
    private var foldListenerInstalled = false
    private var lastFoldSplitDp: Float = -1f
    private var orientationListener: OrientationEventListener? = null
    private var lastEmittedPhysicalOrientation: String = ""
    private var lastEmittedIsTablet: Boolean? = null
    private var pendingOrientation: String? = null
    private var pendingOrientationRunnable: Runnable? = null

    private val micQueue = Executors.newSingleThreadExecutor()
    private val packQueue = Executors.newSingleThreadExecutor()
    private val domainSyncQueue = Executors.newSingleThreadExecutor()
    private val lexiconQueue = Executors.newSingleThreadExecutor()
    private val clipboardQueue = Executors.newSingleThreadExecutor()
    private val updateQueue = Executors.newSingleThreadExecutor()
    private val photoQueue = Executors.newSingleThreadExecutor()

    private val micLifecycleCallbacks = object : Application.ActivityLifecycleCallbacks {
        override fun onActivityCreated(activity: Activity, savedInstanceState: Bundle?) = Unit
        override fun onActivityStarted(activity: Activity) = Unit
        override fun onActivityResumed(activity: Activity) {
            if (activity === PluginHost.activity) observeShares()
            startOrientationMonitoring()
            maybeRecoverMicOnForeground("activityResumed")
            appUpdater.onActivityResumed()
        }
        override fun onActivityPaused(activity: Activity) {
            stopOrientationMonitoring()
            embeddedKeyboard.hide()
        }
        override fun onActivityStopped(activity: Activity) = Unit
        override fun onActivitySaveInstanceState(activity: Activity, outState: Bundle) = Unit
        override fun onActivityDestroyed(activity: Activity) {
            if (activity === shareActivity) {
                shareActivity?.removeOnNewIntentListener(shareListener)
                shareActivity = null
            }
        }
    }

    private val inbox by lazy {
        ShareInbox(PluginHost.context.applicationContext.cacheDir,
            singleLink = { Os.lstat(it.absolutePath).st_nlink == 1L }, report = ::shareError)
    }
    private var shareActivity: ComponentActivity? = null
    private val shareListener = Consumer<Intent> { receiveShare(it) }

    private fun observeShares(scan: Boolean = true) = runOnMain {
        registerMicLifecycleOnce()
        val activity = PluginHost.activity as? ComponentActivity ?: return@runOnMain
        if (shareActivity !== activity) {
            shareActivity?.removeOnNewIntentListener(shareListener)
            shareActivity = activity
            activity.addOnNewIntentListener(shareListener)
        }
        activity.intent?.let(::receiveShare)
        if (scan) shareQueue.execute { runCatching { inbox.consumePendingShare() } }
    }

    private fun shareError(id: String, code: String) {
        val message = when (code) {
            "too_large" -> "分享内容过大"
            "too_many" -> "分享文件或待处理批次过多"
            "no_space" -> "存储空间不足"
            "expired" -> "分享内容已过期"
            "mixed_content" -> "请将文件与正文分开分享"
            else -> "无法读取分享内容，请重新分享"
        }
        runOnMain { Toast.makeText(PluginHost.context, message, Toast.LENGTH_LONG).show() }
        PluginHost.emit("remoteinput", "system-share-error", JSONObject().put("batchId", id).put("code", code))
    }

    private fun shareCode(error: Exception): String = when {
        error is ShareError -> error.code
        generateSequence<Throwable>(error) { it.cause }.any {
            it is android.system.ErrnoException && it.errno == android.system.OsConstants.ENOSPC
        } -> "no_space"
        else -> "unreadable"
    }

    // Keep a stalled provider off the inbox writer so pull and finish can still run.
    private fun <T> providerCall(block: () -> T): T {
        val task = providerQueue.submit<T> { block() }
        return try {
            task.get(30, TimeUnit.SECONDS)
        } catch (_: TimeoutException) {
            task.cancel(true)
            throw ShareError("unreadable")
        } catch (error: java.util.concurrent.ExecutionException) {
            throw error.cause as? Exception ?: ShareError("unreadable")
        }
    }

    @Suppress("DEPRECATION")
    private fun shareSource(uri: Uri, hint: String?): ShareSource {
        val context = PluginHost.context.applicationContext
        val authority = uri.authority?.substringAfterLast('@') ?: throw ShareError("invalid")
        if (uri.scheme != "content" || authority.isBlank() || authority.startsWith(context.packageName + ".") ||
            context.packageManager.resolveContentProvider(authority, 0)?.applicationInfo?.uid == android.os.Process.myUid()) {
            throw ShareError("invalid")
        }
        if (context.checkUriPermission(uri, android.os.Process.myPid(), android.os.Process.myUid(),
                Intent.FLAG_GRANT_READ_URI_PERMISSION) != PackageManager.PERMISSION_GRANTED) throw ShareError("unreadable")
        val resolver = context.contentResolver
        val columns = arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE)
        val name = providerCall {
            runCatching {
                resolver.query(uri, columns, null, null, null)?.use { cursor ->
                    val column = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                    if (column >= 0 && cursor.moveToFirst()) cursor.getString(column) else null
                }
            }.getOrNull()
        }
        val mime = providerCall { runCatching { resolver.getType(uri) }.getOrNull() } ?: hint.orEmpty()
        return ShareSource(name.orEmpty(), mime) {
            object : InputStream() {
                // Open lazily so even a late open after timeout is followed by close on the same queue.
                private val stream = lazy { resolver.openInputStream(uri) ?: throw ShareError("unreadable") }
                override fun read() = providerCall { stream.value.read() }
                override fun read(buffer: ByteArray, offset: Int, length: Int) = providerCall {
                    stream.value.read(buffer, offset, length)
                }
                override fun close() {
                    if (stream.isInitialized()) stream.value.close()
                    else providerQueue.execute { if (stream.isInitialized()) runCatching { stream.value.close() } }
                }
            }
        }
    }

    @Suppress("DEPRECATION")
    private fun receiveShare(intent: Intent) {
        val action = intent.action
        if (action != Intent.ACTION_SEND && action != Intent.ACTION_SEND_MULTIPLE) return
        if (seenShares.put(intent, true) != null) return
        val id = UUID.randomUUID().toString()
        val hint = intent.type
        val uris = linkedSetOf<Uri>()
        val texts = mutableListOf<String>()
        fun addUri(value: Any?) {
            uris.add(value as? Uri ?: throw ShareError("invalid"))
            if (uris.size > 9) throw ShareError("too_many")
        }
        try {
            if (intent.hasExtra(Intent.EXTRA_STREAM)) {
                if (action == Intent.ACTION_SEND_MULTIPLE) {
                    val streams: List<*>? = if (Build.VERSION.SDK_INT >= 33) {
                        intent.getParcelableArrayListExtra(Intent.EXTRA_STREAM, Uri::class.java)
                    } else intent.getParcelableArrayListExtra<Uri>(Intent.EXTRA_STREAM)
                    if (streams.isNullOrEmpty()) throw ShareError("invalid")
                    streams.forEach(::addUri)
                } else {
                    addUri(if (Build.VERSION.SDK_INT >= 33) intent.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java)
                        else intent.getParcelableExtra<Uri>(Intent.EXTRA_STREAM))
                }
            }
            if (intent.hasExtra(Intent.EXTRA_TEXT)) {
                when (val extra = intent.extras?.get(Intent.EXTRA_TEXT)) {
                    is CharSequence -> texts.add(extra.toString())
                    is List<*> -> extra.forEach { texts.add((it as? CharSequence ?: throw ShareError("invalid")).toString()) }
                    else -> throw ShareError("invalid")
                }
            }
            val mirrors = texts.toMutableList()
            intent.clipData?.let { clip ->
                for (i in 0 until clip.itemCount) {
                    val item = clip.getItemAt(i)
                    item.uri?.let(::addUri)
                    item.text?.toString()?.let { if (!mirrors.remove(it)) texts.add(it) }
                    if (item.uri == null && item.text == null) throw ShareError("invalid")
                }
            }
            val body = texts.filterNot { text -> uris.any { it.toString() == text } }.joinToString("\n")
            fun enqueue() = shareQueue.execute {
                val payload = try {
                    inbox.stage(id, body.takeIf { uris.isEmpty() }, uris.map { shareSource(it, hint) })
                } catch (error: Exception) {
                    shareError(id, shareCode(error))
                    return@execute
                }
                PluginHost.emit("remoteinput", "system-share", payload)
            }
            if (uris.isNotEmpty() && body.isNotBlank()) {
                val activity = shareActivity ?: throw ShareError("mixed_content")
                try {
                    AlertDialog.Builder(activity).setMessage("仅分享文件，正文未包含")
                        .setNegativeButton(android.R.string.cancel, null)
                        .setPositiveButton(android.R.string.ok) { _, _ -> enqueue() }.show()
                } catch (_: Exception) { throw ShareError("mixed_content") }
            } else enqueue()
        } catch (error: Exception) {
            shareError(id, (error as? ShareError)?.code ?: "invalid")
        } finally {
            intent.action = null
            intent.clipData = null
            intent.replaceExtras(null as Bundle?)
        }
    }

    private fun runOnMain(block: () -> Unit) {
        if (Looper.myLooper() == Looper.getMainLooper()) {
            block()
        } else {
            mainHandler.post(block)
        }
    }

    private fun registerMicLifecycleOnce() {
        if (micLifecycleRegistered) return
        synchronized(this) {
            if (micLifecycleRegistered) return
            val app = PluginHost.context.applicationContext as? Application ?: return
            app.registerActivityLifecycleCallbacks(micLifecycleCallbacks)
            micLifecycleRegistered = true
        }
    }
    private val packs by lazy { IMEPackStore(File(PluginHost.context.noBackupFilesDir, "ime"), Os::rename) }
    private val userLexicon by lazy { UserLexiconStore(PluginHost.context.noBackupFilesDir) }
    private val syncedClipboard by lazy { SyncedClipboardStore(PluginHost.context.noBackupFilesDir) }
    private val lanBrowser by lazy { LANBrowser(PluginHost.context) }
    private val embeddedKeyboard by lazy { EmbeddedKeyboardController(PluginHost.context, packs, userLexicon) }
    private val appUpdater by lazy { AppUpdater(PluginHost.context) }

    private fun readSystemClipboardText(): String = runCatching {
        val cm = PluginHost.context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return@runCatching ""
        val clip = cm.primaryClip ?: return@runCatching ""
        if (clip.itemCount <= 0) return@runCatching ""
        val raw = clip.getItemAt(0)?.coerceToText(PluginHost.context)?.toString().orEmpty()
        SyncedClipboardStore.capUtf8(raw, SyncedClipboardStore.MAX_TEXT_BYTES)
    }.getOrDefault("")

    private fun writeSystemClipboardText(text: String) {
        val cm = PluginHost.context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
        cm.setPrimaryClip(ClipData.newPlainText("Mypeless", text))
    }

    private fun applyIMEPack(args: JSONObject) {
        val op = args.getString("op")
        val source = args.get("source") as String
        val epochStr = args.get("epoch") as String
        val epoch = epochStr.toULong()
        require(epoch > 0uL && epoch.toString() == epochStr)
        if (op == "recommend") {
            val array = args.getJSONArray("packs")
            require(array.length() <= IMEPackStore.MAX_DOMAINS)
            val recommendations = mutableListOf<IMEPackStore.DomainRecommendation>()
            for (i in 0 until array.length()) {
                val item = array.getJSONObject(i)
                val id = item.get("id") as String
                val rev = item.get("rev") as String
                val rawBytes = item.get("bytes")
                require(rawBytes is Int || rawBytes is Long)
                val bytes = (rawBytes as Number).toLong()
                val sha = item.get("sha") as String
                val url = item.get("url") as String
                recommendations.add(IMEPackStore.DomainRecommendation(id, rev, bytes, sha, url))
            }
            packs.apply(op, source, epoch, recommendations = recommendations)
            SharedPinyinEngine.notifyBasePacksUpdated()
            val saved = packs.recommendations()
            if (saved.isNotEmpty()) {
                domainSyncQueue.execute { syncRecommendedDomainsOnWifi(saved) }
            }
            return
        }
        if (op != "install") {
            packs.apply(op, source, epoch)
            SharedPinyinEngine.notifyBasePacksUpdated()
            return
        }
        val data = args.getString("data")
        require(data.length <= (PinyinPack.PERSONAL_LIMIT + 2) / 3 * 4)
        val bytes = Base64.decode(data, Base64.NO_WRAP)
        require(Base64.encodeToString(bytes, Base64.NO_WRAP) == data)
        packs.apply(op, source, epoch, args.get("base") as Int, args.get("rev") as String, args.getString("sha"), bytes)
        SharedPinyinEngine.notifyBasePacksUpdated()
    }

    private fun isOnWifi(): Boolean {
        val cm = PluginHost.context.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return false
        val network = cm.activeNetwork ?: return false
        val caps = cm.getNetworkCapabilities(network) ?: return false
        return caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)
    }

    private fun fileSha256(file: File): String? = runCatching {
        val md = MessageDigest.getInstance("SHA-256")
        file.inputStream().use { input ->
            val buf = ByteArray(16384)
            while (true) {
                val n = input.read(buf)
                if (n <= 0) break
                md.update(buf, 0, n)
            }
        }
        md.digest().joinToString("") { "%02x".format(it) }
    }.getOrNull()

    private fun syncRecommendedDomainsOnWifi(recommendations: List<IMEPackStore.DomainRecommendation>) {
        if (!isOnWifi()) return
        for (rec in recommendations.take(IMEPackStore.MAX_DOMAINS)) {
            if (!isOnWifi()) return
            val existing = runCatching { packs.domainFile(rec.id) }.getOrNull() ?: continue
            if (existing.isFile && existing.length() == rec.bytes && fileSha256(existing) == rec.sha) {
                continue
            }
            runCatching {
                val conn = (URL(rec.url).openConnection() as HttpURLConnection).apply {
                    instanceFollowRedirects = true
                    useCaches = false
                    connectTimeout = 8000
                    readTimeout = 30000
                }
                try {
                    if (conn.responseCode != 200) return@runCatching
                    val out = ByteArrayOutputStream(rec.bytes.toInt().coerceIn(1024, PinyinPack.DOMAIN_LIMIT))
                    conn.inputStream.use { input ->
                        val buf = ByteArray(16384)
                        var total = 0L
                        while (true) {
                            val n = input.read(buf)
                            if (n <= 0) break
                            total += n
                            if (total > PinyinPack.DOMAIN_LIMIT) return@runCatching
                            out.write(buf, 0, n)
                        }
                    }
                    val bytes = out.toByteArray()
                    if (bytes.size.toLong() == rec.bytes) {
                        packs.installDomain(rec, bytes)
                        SharedPinyinEngine.notifyBasePacksUpdated()
                    }
                } finally {
                    conn.disconnect()
                }
            }
        }
    }

    private fun imePackState(): JSONObject {
        val active = packs.active()
        val pack = runCatching { packs.read(active) }.getOrNull()
        val domains = JSONArray().apply {
            packs.installedDomainIds().forEach { put(it) }
        }
        return JSONObject().put("source", active.source).put("epoch", active.epoch.toString())
            .put("base", 1).put("rev", pack?.revision?.toString() ?: "0").put("sha", pack?.sha.orEmpty())
            .put("domains", domains)
    }

    private fun readBundledSeedWordCount(): Int? = runCatching {
        PluginHost.context.assets.open("ime/base-zh.pack").use { input ->
            val head = ByteArray(32)
            var read = 0
            while (read < head.size) {
                val n = input.read(head, read, head.size - read)
                if (n <= 0) return@runCatching null
                read += n
            }
            IMEPackStore.readMpy1WordCount(head)
        }
    }.getOrNull()

    private fun imeDictStatus(syncingOverride: Boolean? = null): JSONObject {
        val manifest = packs.installedBaseManifest()
        val isFull = manifest != null
        val tier = if (isFull) IMEPackStore.BASE_TIER_FULL else "seed"
        val version = manifest?.version ?: "seed"
        val wordCountEstimate = if (isFull) {
            IMEPackStore.readMpy1WordCount(packs.basePackFile(IMEPackStore.BASE_ID_ZH)) ?: 260_000
        } else {
            readBundledSeedWordCount() ?: 20_000
        }
        val lmInstalled = packs.isLmInstalled()
        val lmVersion = if (lmInstalled) packs.installedLmVersion() else ""
        val syncedPersonalWords = runCatching {
            val active = packs.active()
            if (active.source.isEmpty()) 0 else IMEPackStore.readMpy1WordCount(packs.file(active)) ?: 0
        }.getOrDefault(0)
        val personalCount = if (syncedPersonalWords > 0) {
            syncedPersonalWords + userLexicon.unsyncedWordCount()
        } else {
            userLexicon.wordCount()
        }
        val domainNames = packs.installedDomainIds()
        val domainsArr = JSONArray().apply { domainNames.forEach { put(it) } }
        val meta = packs.readSyncMeta()
        val syncSource = if (!isFull && meta.lastSyncAt == 0L) "seed" else meta.lastSyncSource
        val syncing = syncingOverride ?: IMEBasePackSyncer.isRunning()
        return JSONObject()
            .put("tier", tier)
            .put("version", version)
            .put("wordCountEstimate", wordCountEstimate)
            .put("lmInstalled", lmInstalled)
            .put("lmVersion", lmVersion)
            .put("personalCount", personalCount)
            .put("domainCount", domainNames.size)
            .put("domainNames", domainsArr)
            .put("syncing", syncing)
            .put("lastSyncAt", meta.lastSyncAt)
            .put("lastSyncSource", syncSource)
            .put("lastError", meta.lastError)
    }

    private fun saveIMEConfig(config: JSONObject) {
        val edit = PluginHost.context.getSharedPreferences("mypeless_ime_config", android.content.Context.MODE_PRIVATE).edit()
        val hasHost = config.optString("ip").isNotEmpty() || (config.optJSONArray("hosts")?.length() ?: 0) > 0
        if (!hasHost) {
            edit.remove("config")
        } else {
            edit.putString("config", config.toString())
        }
        edit.apply()
        HostComputeBridge.notifyConfigUpdated(config)
        if (hasHost) {
            IMEBasePackSyncer.triggerSync(
                context = PluginHost.context,
                allowCloudFallback = true,
                force = true,
                onUpdated = { SharedPinyinEngine.notifyBasePacksUpdated() },
                onComplete = {
                    packQueue.execute {
                        runCatching { PluginHost.emit("remoteinput", "imeDictStatus", imeDictStatus()) }
                    }
                }
            )
        }
    }

    private fun loadIMEConfig() = readIMEConfig(PluginHost.context)

    private fun saveIMEPrefs(args: JSONObject) {
        val prefs = PluginHost.context.getSharedPreferences("mypeless_ime_prefs", Context.MODE_PRIVATE)
        val edit = prefs.edit()
        if (args.has("keyboardHeight") && !args.isNull("keyboardHeight")) {
            val normalized = KeyboardHeightPreset.fromPref(args.optString("keyboardHeight")).prefValue
            edit.putString("keyboardHeight", normalized)
        }
        if (args.has("clipboardPreview") && !args.isNull("clipboardPreview")) {
            edit.putBoolean("clipboardPreview", args.optBoolean("clipboardPreview"))
        }
        if (args.has("aiCandidateEnabled") && !args.isNull("aiCandidateEnabled")) {
            edit.putBoolean("aiCandidateEnabled", args.optBoolean("aiCandidateEnabled"))
        }
        edit.apply()
    }

    private fun loadIMEPrefs(): JSONObject {
        val prefs = PluginHost.context.getSharedPreferences("mypeless_ime_prefs", Context.MODE_PRIVATE)
        val height = KeyboardHeightPreset.fromPref(prefs.getString("keyboardHeight", null)).prefValue
        val out = JSONObject().put("keyboardHeight", height)
        if (prefs.contains("clipboardPreview")) {
            out.put("clipboardPreview", prefs.getBoolean("clipboardPreview", false))
        }
        if (prefs.contains("aiCandidateEnabled")) {
            out.put("aiCandidateEnabled", prefs.getBoolean("aiCandidateEnabled", true))
        }
        return out
    }

    private fun keyboardStatus(): JSONObject {
        val imm = PluginHost.context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
        val enabled = imm?.enabledInputMethodList?.any { it.serviceName.contains("MypelessIME") } == true
        return JSONObject().put("enabled", enabled).put("platform", "android")
    }

    private fun openAppSettings(picker: Boolean) {
        val context = PluginHost.context
        if (picker) {
            val imm = context.getSystemService(Context.INPUT_METHOD_SERVICE) as? InputMethodManager
            imm?.showInputMethodPicker()
            return
        }
        val intent = Intent(Settings.ACTION_INPUT_METHOD_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        context.startActivity(intent)
    }

    private fun resetServiceStateOnFailure() {
        KeepAliveService.state = KeepAliveService.State.STOPPED
        KeepAliveService.actualMic = false
        pendingServiceMic = false
        KeepAliveService.markApplied()
        runOnMain { HandsetSensors.serviceReady(false) }
    }

    private fun updateService(wantMic: Boolean = wantRecording || recorder != null, waitForApply: Boolean = false) {
        val context = PluginHost.context
        val intent = Intent(context, KeepAliveService::class.java).putExtra("mic", wantMic)
        val seqBefore = KeepAliveService.currentApplySeq()
        val currentState = KeepAliveService.state
        if (!keepAlive) {
            runOnMain { HandsetSensors.serviceReady(false) }
            if (currentState != KeepAliveService.State.STOPPED) {
                KeepAliveService.state = KeepAliveService.State.STOPPED
                KeepAliveService.actualMic = false
                pendingServiceMic = false
                KeepAliveService.markApplied()
                context.stopService(intent)
            }
            return
        }
        if (!wantMic) {
            runOnMain { HandsetSensors.serviceReady(false) }
        }
        if (currentState == KeepAliveService.State.RUNNING && KeepAliveService.actualMic == wantMic) {
            pendingServiceMic = wantMic
            return
        }
        if (currentState == KeepAliveService.State.STARTING && pendingServiceMic == wantMic) {
            if (waitForApply && wantMic && !KeepAliveService.actualMic && Looper.myLooper() != Looper.getMainLooper()) {
                KeepAliveService.awaitApplied(seqBefore, SERVICE_APPLY_WAIT_MS)
            }
            return
        }
        try {
            if (currentState == KeepAliveService.State.STOPPED) {
                KeepAliveService.state = KeepAliveService.State.STARTING
                pendingServiceMic = wantMic
                context.startForegroundService(intent.putExtra("fgs", true))
            } else {
                pendingServiceMic = wantMic
                try {
                    context.startService(intent.putExtra("fgs", false))
                } catch (_: IllegalStateException) {
                    KeepAliveService.state = KeepAliveService.State.STARTING
                    context.startForegroundService(intent.putExtra("fgs", true))
                }
            }
        } catch (e: Exception) {
            Log.w("Mypeless", "KeepAliveService start failed (mic=$wantMic): ${e.javaClass.simpleName}")
            resetServiceStateOnFailure()
            throw e
        }
        if (waitForApply && wantMic && Looper.myLooper() != Looper.getMainLooper()) {
            KeepAliveService.awaitApplied(seqBefore, SERVICE_APPLY_WAIT_MS)
        }
    }

    private fun handsetHaptic(action: String) {
        val vibrator = PluginHost.context.getSystemService(Vibrator::class.java) ?: return
        val effect = when (action) {
            "start" -> VibrationEffect.createWaveform(longArrayOf(0, 18, 52, 26), intArrayOf(0, 80, 0, 150), -1)
            "stop" -> VibrationEffect.createOneShot(36, 170)
            else -> VibrationEffect.createWaveform(longArrayOf(0, 48, 85, 48), intArrayOf(0, 220, 0, 220), -1)
        }
        vibrator.vibrate(effect)
    }

    private fun applySystemBarTheme() {
        val dark = systemBarDark ?: return
        val color = systemBarColor ?: if (dark) 0xFF090C11.toInt() else 0xFFF2F5F9.toInt()
        Handler(Looper.getMainLooper()).post {
            val activity = PluginHost.activity ?: return@post
            val window = activity.window ?: return@post
            window.decorView.setBackgroundColor(color)
            activity.findViewById<View>(android.R.id.content)?.let { content ->
                content.setBackgroundColor(color)
                (content as? android.view.ViewGroup)?.getChildAt(0)?.setBackgroundColor(color)
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                window.isStatusBarContrastEnforced = false
                window.isNavigationBarContrastEnforced = false
            }
            if (Build.VERSION.SDK_INT < 35) {
                @Suppress("DEPRECATION")
                window.statusBarColor = color
                @Suppress("DEPRECATION")
                window.navigationBarColor = color
            }
            val controller = WindowCompat.getInsetsController(window, window.decorView)
            controller.isAppearanceLightStatusBars = !dark
            controller.isAppearanceLightNavigationBars = !dark
        }
    }

    @Suppress("DEPRECATION")
    private fun screenPixelLongEdge(): Int {
        val activity = PluginHost.activity
        val windowManager = activity?.windowManager
            ?: (PluginHost.context.getSystemService(Context.WINDOW_SERVICE) as? WindowManager)
        val fromMode: Int = runCatching<Int> {
            val display = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                activity?.display ?: windowManager?.defaultDisplay
            } else {
                windowManager?.defaultDisplay
            }
            val mode = display?.mode
            if (mode != null && mode.physicalWidth > 0 && mode.physicalHeight > 0) {
                maxOf(mode.physicalWidth, mode.physicalHeight)
            } else {
                0
            }
        }.getOrDefault(0)
        if (fromMode > 0) {
            return fromMode
        }
        val fromBounds: Int = runCatching<Int> {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R && windowManager != null) {
                val bounds = windowManager.maximumWindowMetrics.bounds
                maxOf(bounds.width(), bounds.height())
            } else if (windowManager != null) {
                val dm = android.util.DisplayMetrics()
                windowManager.defaultDisplay?.getRealMetrics(dm)
                maxOf(dm.widthPixels, dm.heightPixels)
            } else {
                0
            }
        }.getOrDefault(0)
        if (fromBounds > 0) {
            return fromBounds
        }
        return runCatching<Int> {
            val dm = PluginHost.context.resources.displayMetrics
            maxOf(dm.widthPixels, dm.heightPixels)
        }.getOrDefault(0)
    }

    override fun call(method: String, args: JSONObject, reply: PluginReply) {
        try {
            when (method) {
                "consumePendingShare", "markShareAttempt", "finishPendingShare" -> return runOnMain {
                    if (method == "consumePendingShare") observeShares(scan = false)
                    shareQueue.execute {
                        val result = try {
                            if (method == "consumePendingShare") inbox.consumePendingShare() else {
                                val id = args.optString("batchId")
                                if (method == "markShareAttempt") inbox.markShareAttempt(id)
                                else inbox.finishPendingShare(id, args.optString("outcome"))
                                JSONObject().put("ok", true)
                            }
                        } catch (error: Exception) {
                            reply.failure(PluginFailure(shareCode(error)))
                            return@execute
                        }
                        reply.success(result)
                    }
                }
                "screenVideoCapabilities" -> {
                    val caps = ScreenStream.capabilities()
                    val longEdge = screenPixelLongEdge()
                    if (longEdge > 0) {
                        caps.put("pixelLongEdge", longEdge)
                    }
                    reply.success(caps)
                }
                "applyIMEPack", "imePackState" -> return packQueue.execute {
                    try {
                        if (method == "applyIMEPack") applyIMEPack(args)
                        reply.success(imePackState())
                    } catch (_: Exception) {
                        reply.failure(PluginFailure(method))
                    }
                }
                "imeDictStatus" -> return packQueue.execute {
                    try {
                        reply.success(imeDictStatus())
                    } catch (_: Exception) {
                        reply.failure(PluginFailure(method))
                    }
                }
                "imeDictSyncNow" -> return packQueue.execute {
                    try {
                        val allowCloud = args.optBoolean("allowCloudFallback", true)
                        val force = args.optBoolean("force", true)
                        val initial = imeDictStatus(syncingOverride = true)
                        PluginHost.emit("remoteinput", "imeDictStatus", initial)
                        reply.success(initial)
                        val savedRecs = packs.recommendations()
                        if (savedRecs.isNotEmpty()) {
                            domainSyncQueue.execute { syncRecommendedDomainsOnWifi(savedRecs) }
                        }
                        IMEBasePackSyncer.triggerSync(
                            context = PluginHost.context,
                            allowCloudFallback = allowCloud,
                            force = force,
                            onUpdated = { SharedPinyinEngine.notifyBasePacksUpdated() },
                            onComplete = {
                                packQueue.execute {
                                    runCatching {
                                        PluginHost.emit("remoteinput", "imeDictStatus", imeDictStatus(syncingOverride = false))
                                    }
                                }
                            }
                        )
                    } catch (_: Exception) {
                        reply.failure(PluginFailure(method))
                    }
                }
                "imeSyncUserDomains" -> return domainSyncQueue.execute {
                    try {
                        val res = IMEBasePackSyncer.syncUserDomainsNow(PluginHost.context)
                        if (res == BasePackSyncResult.UPDATED) {
                            packQueue.execute {
                                runCatching {
                                    PluginHost.emit("remoteinput", "imeDictStatus", imeDictStatus())
                                }
                            }
                        }
                        val out = imePackState()
                            .put("updated", res == BasePackSyncResult.UPDATED)
                            .put("revision", packs.userDomainsManifest()?.revision ?: "empty")
                        reply.success(out)
                    } catch (_: Exception) {
                        reply.failure(PluginFailure(method))
                    }
                }
                "imeLearnPending" -> return lexiconQueue.execute {
                    try {
                        val limit = args.optInt("limit", 16).coerceIn(0, 16)
                        val entries = userLexicon.pendingSyncEntries(limit)
                        val arr = JSONArray()
                        for (entry in entries) {
                            val obj = JSONObject()
                                .put("text", entry.text)
                                .put("count", entry.count)
                                .put("lastUsedAt", entry.lastUsedAt)
                            if (!entry.pinyin.isNullOrEmpty()) {
                                obj.put("pinyin", entry.pinyin)
                            }
                            arr.put(obj)
                        }
                        reply.success(JSONObject().put("entries", arr))
                    } catch (_: Exception) {
                        reply.failure(PluginFailure(method))
                    }
                }
                "imeLearnMark" -> return lexiconQueue.execute {
                    try {
                        val arr = args.getJSONArray("entries")
                        val entries = ArrayList<UserLexiconStore.SyncEntry>(arr.length())
                        for (i in 0 until arr.length()) {
                            val obj = arr.getJSONObject(i)
                            val text = obj.getString("text")
                            val pinyin = obj.optString("pinyin", "").ifEmpty { null }
                            val count = obj.getInt("count")
                            val lastUsedAt = obj.getLong("lastUsedAt")
                            entries.add(UserLexiconStore.SyncEntry(text, pinyin, count, lastUsedAt))
                        }
                        userLexicon.markSynced(entries)
                        reply.success(null)
                    } catch (_: Exception) {
                        reply.failure(PluginFailure(method))
                    }
                }
                "deviceName" -> return reply.success(JSONObject().put("name", mypelessDeviceName(PluginHost.context)))
                "updateCacheInfo" -> return updateQueue.execute {
                    try {
                        reply.success(appUpdater.cacheInfo(args.optString("keepPath", "")))
                    } catch (_: Exception) {
                        reply.failure(PluginFailure(method))
                    }
                }
                "canInstallPackages" -> return reply.success(
                    JSONObject().put("allowed", appUpdater.canRequestPackageInstalls())
                )
                "openInstallPermissionSettings" -> {
                    val pending = args.optString("path", "")
                    runOnMain {
                        val opened = appUpdater.openInstallPermissionSettings(pending)
                        reply.success(JSONObject().put("opened", opened))
                    }
                    return
                }
                "installApk" -> {
                    val path = args.optString("path", "")
                    val (file, needsPermission) = appUpdater.prepareInstall(path)
                    if (file == null) {
                        return reply.failure(PluginFailure(method))
                    }
                    if (needsPermission) {
                        return reply.success(JSONObject().put("started", false).put("needsPermission", true))
                    }
                    runOnMain {
                        try {
                            appUpdater.launchInstaller(file)
                            reply.success(JSONObject().put("started", true).put("needsPermission", false))
                        } catch (_: Exception) {
                            reply.failure(PluginFailure(method))
                        }
                    }
                    return
                }
                "cleanupUpdateApks" -> return updateQueue.execute {
                    try {
                        val removed = appUpdater.cleanup(
                            keepPath = args.optString("keepPath", ""),
                            maxAgeMs = args.optLong("maxAgeMs", 0L)
                        )
                        reply.success(JSONObject().put("removed", removed))
                    } catch (_: Exception) {
                        reply.failure(PluginFailure(method))
                    }
                }
                "setSyncedClipboard" -> {
                    val text = args.optString("text", "")
                    if (!SyncedClipboardStore.isValidText(text)) {
                        return reply.failure(PluginFailure(method))
                    }
                    val id = args.optString("id", "")
                    val sha256 = args.optString("sha256", "")
                    val preview = args.optString("preview", "")
                    val originName = args.optString("originName", "")
                    val rawCreated = args.optLong("createdAtMs", 0L)
                    val createdAtMs = if (rawCreated > 0L) rawCreated else System.currentTimeMillis()
                    val autoWrite = args.optBoolean("autoWrite", false)
                    val item = SyncedClipboardStore.Item(
                        id = id,
                        sha256 = sha256,
                        text = text,
                        preview = preview,
                        originName = originName,
                        createdAtMs = createdAtMs
                    )
                    return clipboardQueue.execute {
                        try {
                            if (!syncedClipboard.save(item, notify = true)) {
                                reply.failure(PluginFailure(method))
                                return@execute
                            }
                            if (autoWrite) {
                                Handler(Looper.getMainLooper()).post {
                                    try {
                                        writeSystemClipboardText(text)
                                        reply.success(null)
                                    } catch (_: Exception) {
                                        reply.failure(PluginFailure(method))
                                    }
                                }
                            } else {
                                reply.success(null)
                            }
                        } catch (_: Exception) {
                            reply.failure(PluginFailure(method))
                        }
                    }
                }
                "readClipboard" -> {
                    Handler(Looper.getMainLooper()).post {
                        try {
                            val text = readSystemClipboardText()
                            reply.success(JSONObject().put("text", text))
                        } catch (_: Exception) {
                            reply.failure(PluginFailure(method))
                        }
                    }
                    return
                }
                "writeClipboard" -> {
                    val text = args.optString("text", "")
                    if (!SyncedClipboardStore.isValidText(text)) {
                        return reply.failure(PluginFailure(method))
                    }
                    Handler(Looper.getMainLooper()).post {
                        try {
                            writeSystemClipboardText(text)
                            reply.success(null)
                        } catch (_: Exception) {
                            reply.failure(PluginFailure(method))
                        }
                    }
                    return
                }
                "saveIMEConfig" -> saveIMEConfig(args)
                "loadIMEConfig" -> return reply.success(loadIMEConfig())
                "syncHostState" -> HostComputeBridge.updateHostState(args)
                "computeProxyResponse" -> HostComputeBridge.handleProxyResponse(args)
                "saveIMEPrefs" -> saveIMEPrefs(args)
                "loadIMEPrefs" -> return reply.success(loadIMEPrefs())
                "showBuiltinKeyboard" -> embeddedKeyboard.show(args)
                "updateBuiltinKeyboard" -> embeddedKeyboard.update(args)
                "hideBuiltinKeyboard" -> embeddedKeyboard.hide()
                "pickPhotos" -> {
                    handlePickPhotos(args, reply)
                    return
                }
                "startLANDiscovery" -> lanBrowser.start()
                "stopLANDiscovery" -> lanBrowser.stop()
                "keyboardStatus" -> return reply.success(keyboardStatus())
                "openAppSettings" -> openAppSettings(args.optBoolean("picker"))
                "micModeStatus", "showMicModes" -> return reply.success(JSONObject().put("supported", false))
                "observe" -> {
                    observeShares()
                    startOrientationMonitoring()
                    PluginHost.activity?.let { activity ->
                        val window = activity.window
                        val original = window.callback
                        if (original != null && original !is Observer) window.callback = Observer(original)
                        installDropListener(activity, window.decorView)
                        installFoldObserver(activity, window.decorView)
                        applySystemBarTheme()
                    }
                }
                "resumeMic" -> {
                    registerMicLifecycleOnce()
                    maybeRecoverMicOnForeground("resumeMic")
                }
                "setVolumeControl" -> {
                    volumeControlEnabled = args.optBoolean("enabled")
                    if (volumeControlEnabled) {
                        PluginHost.activity?.window?.let { window ->
                            val original = window.callback
                            if (original != null && original !is Observer) window.callback = Observer(original)
                        }
                    }
                }
                "setSystemBarTheme" -> {
                    val dark = args.optBoolean("dark")
                    val bgHex = args.optString("bg")
                    systemBarDark = dark
                    systemBarColor = runCatching {
                        if (bgHex.isNotEmpty()) Color.parseColor(bgHex) else null
                    }.getOrNull() ?: if (dark) 0xFF090C11.toInt() else 0xFFF2F5F9.toInt()
                    applySystemBarTheme()
                }
                "setOrientation" -> {
                    val mode = args.optString("mode", "auto").lowercase()
                    val target = when (mode) {
                        "landscape" -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
                        "portrait" -> ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
                        else -> ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
                    }
                    PluginHost.activity?.let { act ->
                        act.runOnUiThread {
                            if (act.requestedOrientation != target) {
                                act.requestedOrientation = target
                            }
                        }
                    }
                }
                "keepAlive" -> {
                    registerMicLifecycleOnce()
                    val enabled = args.optBoolean("enabled")
                    if (enabled && !askedNotifications && Build.VERSION.SDK_INT >= 33 && PluginHost.activity != null) {
                        askedNotifications = true
                        PluginHost.requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS)) { }
                    }
                    return micQueue.execute {
                        try {
                            keepAlive = enabled
                            updateService(wantMic = wantRecording || recorder != null, waitForApply = false)
                            reply.success(null)
                        } catch (_: Exception) {
                            resetServiceStateOnFailure()
                            reply.failure(PluginFailure(method))
                        }
                    }
                }
                "keepScreenOn" -> PluginHost.activity?.window?.let { window ->
                    val flag = WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON
                    if (args.optBoolean("enabled")) window.addFlags(flag) else window.clearFlags(flag)
                }
                "start" -> {
                    registerMicLifecycleOnce()
                    val clickMs = SystemClock.elapsedRealtime()
                    return micQueue.execute {
                        try {
                            wantRecording = true
                            val fgsSeq = if (keepAlive && !KeepAliveService.actualMic) {
                                val seqBefore = KeepAliveService.currentApplySeq()
                                updateService(wantMic = true, waitForApply = false)
                                seqBefore
                            } else {
                                null
                            }
                            startLocked(clickMs = clickMs, awaitFgsSeq = fgsSeq)
                            reply.success(null)
                        } catch (_: Exception) {
                            stopLocked(emitClosed = true, resetWant = true)
                            if (keepAlive && KeepAliveService.state != KeepAliveService.State.STOPPED) {
                                runCatching { updateService(wantMic = false, waitForApply = false) }
                            }
                            reply.failure(PluginFailure(method))
                        }
                    }
                }
                "stop" -> {
                    return micQueue.execute {
                        try {
                            stopLocked(emitClosed = true, resetWant = true)
                            if (keepAlive) {
                                updateService(wantMic = false, waitForApply = false)
                            }
                            reply.success(null)
                        } catch (_: Exception) {
                            resetServiceStateOnFailure()
                            reply.failure(PluginFailure(method))
                        }
                    }
                }
                "handset" -> HandsetSensors.configure(args.optInt("epoch"), args.optBoolean("practice"))
                "handsetHaptic" -> handsetHaptic(args.optString("action"))
                "setCallMuted" -> Unit
                else -> return reply.failure(PluginFailure("NoMethod"))
            }
            reply.success(null)
        } catch (failure: Exception) {
            reply.failure(PluginFailure(method))
        }
    }

    private fun installDropListener(activity: android.app.Activity, view: View) {
        view.setOnDragListener { _, event ->
            when (event.action) {
                DragEvent.ACTION_DRAG_STARTED -> {
                    val desc = event.clipDescription
                    val ok = desc != null && desc.mimeTypeCount > 0
                    if (ok) PluginHost.emit("remoteinput", "dropHover", JSONObject().put("active", true))
                    ok
                }
                DragEvent.ACTION_DRAG_ENTERED -> {
                    PluginHost.emit("remoteinput", "dropHover", JSONObject().put("active", true))
                    true
                }
                DragEvent.ACTION_DRAG_EXITED, DragEvent.ACTION_DRAG_ENDED -> {
                    PluginHost.emit("remoteinput", "dropHover", JSONObject().put("active", false))
                    true
                }
                DragEvent.ACTION_DROP -> {
                    PluginHost.emit("remoteinput", "dropHover", JSONObject().put("active", false))
                    val clip = event.clipData ?: return@setOnDragListener false
                    val perms = if (Build.VERSION.SDK_INT >= 24) activity.requestDragAndDropPermissions(event) else null
                    val uris = ArrayList<Uri>()
                    for (i in 0 until clip.itemCount) {
                        clip.getItemAt(i)?.uri?.takeIf { it.scheme == "content" }?.let { uris.add(it) }
                    }
                    if (uris.isEmpty()) {
                        perms?.release()
                        return@setOnDragListener false
                    }
                    Thread {
                        try {
                            for (uri in uris) {
                                runCatching { stageAndEmitDroppedUri(uri) }
                            }
                        } finally {
                            perms?.release()
                        }
                    }.start()
                    true
                }
                else -> true
            }
        }
    }

    private fun installFoldObserver(activity: Activity, decorView: View) {
        if (foldListenerInstalled) {
            emitFoldMetrics(activity, decorView)
            return
        }
        foldListenerInstalled = true
        decorView.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ ->
            emitFoldMetrics(activity, decorView)
        }
        emitFoldMetrics(activity, decorView)
    }

    private fun emitFoldMetrics(activity: Activity, decorView: View) {
        runCatching {
            val w = decorView.width
            val h = decorView.height
            if (w <= 0 || h <= 0) return
            val density = activity.resources.displayMetrics.density.coerceAtLeast(1f)
            var splitDp = 0f
            if (Build.VERSION.SDK_INT >= 28) {
                val rects = decorView.rootWindowInsets?.displayCutout?.boundingRects.orEmpty()
                for (r in rects) {
                    val spansWidth = r.width() >= (w * 0.75f).toInt()
                    val isInteriorY = r.top > (h * 0.25f).toInt() && r.bottom < (h * 0.75f).toInt()
                    if (spansWidth && isInteriorY) {
                        splitDp = ((r.top + r.bottom) * 0.5f) / density
                        break
                    }
                }
            }
            if (splitDp != lastFoldSplitDp) {
                lastFoldSplitDp = splitDp
                PluginHost.emit("remoteinput", "foldMetrics", JSONObject().put("splitY", splitDp.toDouble()))
            }
            if (lastEmittedIsTablet != null && lastEmittedIsTablet != isTabletDevice()) {
                emitDeviceOrientation("")
            }
        }
    }

    private fun isTabletDevice(): Boolean {
        return PluginHost.context.resources.configuration.smallestScreenWidthDp >= 600
    }

    private fun emitDeviceOrientation(orientation: String) {
        val tablet = isTabletDevice()
        if (orientation.isEmpty() && lastEmittedIsTablet == tablet) return
        if (orientation.isNotEmpty() && orientation == lastEmittedPhysicalOrientation && lastEmittedIsTablet == tablet) return
        if (orientation.isNotEmpty()) {
            lastEmittedPhysicalOrientation = orientation
        }
        lastEmittedIsTablet = tablet
        val payload = JSONObject().put("isTablet", tablet)
        if (orientation.isNotEmpty()) {
            payload.put("orientation", orientation)
        }
        PluginHost.emit("remoteinput", "deviceOrientation", payload)
    }

    private fun startOrientationMonitoring() {
        runOnMain {
            val listener = orientationListener ?: object : OrientationEventListener(PluginHost.context) {
                override fun onOrientationChanged(angle: Int) {
                    if (angle == ORIENTATION_UNKNOWN) return
                    val next = when {
                        angle <= 25 || angle >= 335 -> "portrait"
                        angle in 65..115 || angle in 245..295 -> "landscape"
                        else -> return
                    }
                    if (next == lastEmittedPhysicalOrientation && lastEmittedIsTablet == isTabletDevice()) {
                        pendingOrientationRunnable?.let { mainHandler.removeCallbacks(it) }
                        pendingOrientationRunnable = null
                        pendingOrientation = null
                        return
                    }
                    if (next == pendingOrientation) return
                    pendingOrientationRunnable?.let { mainHandler.removeCallbacks(it) }
                    pendingOrientation = next
                    val task = Runnable {
                        pendingOrientationRunnable = null
                        pendingOrientation = null
                        emitDeviceOrientation(next)
                    }
                    pendingOrientationRunnable = task
                    mainHandler.postDelayed(task, 180L)
                }
            }.also { orientationListener = it }
            if (listener.canDetectOrientation()) {
                listener.enable()
            }
            emitDeviceOrientation(lastEmittedPhysicalOrientation)
        }
    }

    private fun stopOrientationMonitoring() {
        runOnMain {
            pendingOrientationRunnable?.let { mainHandler.removeCallbacks(it) }
            pendingOrientationRunnable = null
            pendingOrientation = null
            orientationListener?.disable()
        }
    }

    private fun handlePickPhotos(args: JSONObject, reply: PluginReply) {
        val rawLimit = args.optInt("limit", 9)
        val limit = if (rawLimit <= 0) 9 else rawLimit.coerceAtMost(50)
        val allowCamera = args.optBoolean("allowCamera", false)
        val cameraTitle = args.optString("cameraTitle", "").ifBlank { "拍照" }
        val libraryTitle = args.optString("libraryTitle", "").ifBlank { "从相册选取" }
        val cancelTitle = args.optString("cancelTitle", "").ifBlank { "取消" }

        val activity = PluginHost.activity ?: return reply.failure(PluginFailure("NoActivity"))
        val answered = AtomicBoolean(false)
        val replyPaths: (List<String>) -> Unit = { paths ->
            if (answered.compareAndSet(false, true)) {
                reply.success(JSONObject().put("paths", JSONArray(paths)))
            }
        }
        val replyError: (String, String) -> Unit = { code, message ->
            if (answered.compareAndSet(false, true)) {
                reply.failure(PluginFailure(code, message))
            }
        }

        val hasCamera = activity.packageManager.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)
        if (allowCamera && hasCamera) {
            val choiceHandled = AtomicBoolean(false)
            runOnMain {
                if (activity.isFinishing || activity.isDestroyed) {
                    replyError("NoActivity", "activity unavailable")
                    return@runOnMain
                }
                val shown = runCatching<Boolean> {
                    AlertDialog.Builder(activity)
                        .setItems(arrayOf(cameraTitle, libraryTitle)) { _, which ->
                            if (choiceHandled.compareAndSet(false, true)) {
                                if (which == 0) {
                                    launchCameraCapture(replyPaths, replyError)
                                } else {
                                    launchPhotoLibrary(limit, replyPaths, replyError)
                                }
                            }
                        }
                        .setNegativeButton(cancelTitle) { _, _ ->
                            if (choiceHandled.compareAndSet(false, true)) {
                                replyPaths(emptyList())
                            }
                        }
                        .setOnCancelListener {
                            if (choiceHandled.compareAndSet(false, true)) {
                                replyPaths(emptyList())
                            }
                        }
                        .show()
                    true
                }.getOrDefault(false)
                if (!shown) {
                    replyError("NoActivity", "failed to show photo source dialog")
                }
            }
        } else {
            launchPhotoLibrary(limit, replyPaths, replyError)
        }
    }

    private fun launchCameraCapture(
        replyPaths: (List<String>) -> Unit,
        replyError: (String, String) -> Unit
    ) {
        val activity = PluginHost.activity ?: return replyError("NoActivity", "activity unavailable")
        val ctx = PluginHost.context
        if (activity.checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED) {
            PluginHost.requestPermissions(arrayOf(Manifest.permission.CAMERA)) { granted ->
                if (!granted) {
                    replyError("CameraDenied", "camera permission denied")
                } else {
                    startCameraIntent(ctx, replyPaths, replyError)
                }
            }
            return
        }
        startCameraIntent(ctx, replyPaths, replyError)
    }

    private fun startCameraIntent(
        ctx: Context,
        replyPaths: (List<String>) -> Unit,
        replyError: (String, String) -> Unit
    ) {
        runOnMain {
            val dir = File(ctx.cacheDir, "camera").apply { mkdirs() }
            val outFile = File(dir, "photo-${System.currentTimeMillis()}.jpg")
            val uri = try {
                FileProvider.getUriForFile(ctx, "${ctx.packageName}.mygo.files", outFile)
            } catch (_: Exception) {
                outFile.delete()
                replyError("PhotoLoadFailed", "failed to prepare camera output")
                return@runOnMain
            }
            val intent = Intent(MediaStore.ACTION_IMAGE_CAPTURE).apply {
                putExtra(MediaStore.EXTRA_OUTPUT, uri)
                clipData = ClipData.newRawUri("photo", uri)
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
            }
            try {
                PluginHost.startForResult(intent) { resultCode, _ ->
                    if (resultCode != Activity.RESULT_OK || !outFile.isFile || outFile.length() <= 0L) {
                        outFile.delete()
                        replyPaths(emptyList())
                        return@startForResult
                    }
                    photoQueue.execute {
                        normalizeImageFileToJpeg(outFile, outFile, maxLongEdge = 2048, quality = 85, keepOriginalIfSmall = false)
                        if (outFile.isFile && outFile.length() > 0L) {
                            replyPaths(listOf(outFile.absolutePath))
                        } else {
                            outFile.delete()
                            replyError("PhotoLoadFailed", "failed to process captured photo")
                        }
                    }
                }
            } catch (_: ActivityNotFoundException) {
                outFile.delete()
                replyError("NoCamera", "no camera activity found")
            } catch (_: Exception) {
                outFile.delete()
                replyError("NoCamera", "failed to launch camera")
            }
        }
    }

    private fun launchPhotoLibrary(
        limit: Int,
        replyPaths: (List<String>) -> Unit,
        replyError: (String, String) -> Unit
    ) {
        runOnMain {
            val primaryIntent = if (Build.VERSION.SDK_INT >= 33) {
                Intent(MediaStore.ACTION_PICK_IMAGES).apply {
                    if (limit > 1) {
                        val maxSupported = runCatching<Int> { MediaStore.getPickImagesMaxLimit() }.getOrDefault(limit)
                        putExtra(MediaStore.EXTRA_PICK_IMAGES_MAX, minOf(limit, maxSupported))
                    }
                }
            } else {
                null
            }
            val fallbackIntent = Intent(Intent.ACTION_GET_CONTENT).apply {
                type = "image/*"
                addCategory(Intent.CATEGORY_OPENABLE)
                putExtra(Intent.EXTRA_ALLOW_MULTIPLE, limit > 1)
            }
            val handleResult: (Int, Intent?) -> Unit = { resultCode, data ->
                if (resultCode != Activity.RESULT_OK || data == null) {
                    replyPaths(emptyList())
                } else {
                    val uris = ArrayList<Uri>()
                    val clip = data.clipData
                    if (clip != null && clip.itemCount > 0) {
                        for (i in 0 until clip.itemCount) {
                            clip.getItemAt(i)?.uri?.let { uris.add(it) }
                            if (uris.size >= limit) break
                        }
                    } else {
                        data.data?.let { uris.add(it) }
                    }
                    if (uris.isEmpty()) {
                        replyPaths(emptyList())
                    } else {
                        photoQueue.execute {
                            val paths = stagePickedUris(uris)
                            if (paths.isEmpty()) {
                                replyError("PhotoLoadFailed", "failed to load selected photos")
                            } else {
                                replyPaths(paths)
                            }
                        }
                    }
                }
            }
            if (primaryIntent != null) {
                try {
                    PluginHost.startForResult(primaryIntent, handleResult)
                    return@runOnMain
                } catch (_: ActivityNotFoundException) {
                    // Fall back to ACTION_GET_CONTENT below.
                } catch (_: Exception) {
                    // Fall back to ACTION_GET_CONTENT below.
                }
            }
            try {
                PluginHost.startForResult(fallbackIntent, handleResult)
            } catch (_: ActivityNotFoundException) {
                replyError("PhotoLoadFailed", "no photo picker available")
            } catch (_: Exception) {
                replyError("PhotoLoadFailed", "failed to open photo picker")
            }
        }
    }

    private fun stagePickedUris(uris: List<Uri>): List<String> {
        val ctx = PluginHost.context
        val resolver = ctx.contentResolver
        val dir = File(File(ctx.cacheDir, "picked"), System.currentTimeMillis().toString()).apply { mkdirs() }
        val resolved = ArrayList<String>(uris.size)
        for ((index, uri) in uris.withIndex()) {
            val mime = runCatching<String?> { resolver.getType(uri) }.getOrNull()?.lowercase().orEmpty()
            val guessedExt = MimeTypeMap.getSingleton().getExtensionFromMimeType(mime)?.lowercase()
            val rawExt = guessedExt?.takeIf { it.isNotBlank() } ?: "bin"
            val rawFile = File(dir, "raw-$index.$rawExt")
            val copied = runCatching<Boolean> {
                resolver.openInputStream(uri)?.use { input ->
                    rawFile.outputStream().use { output ->
                        input.copyTo(output, bufferSize = 65536)
                    }
                } ?: return@runCatching false
                rawFile.isFile && rawFile.length() > 0L
            }.getOrDefault(false)
            if (!copied) {
                rawFile.delete()
                continue
            }
            if (mime == "image/gif" || rawExt == "gif") {
                val gifFile = File(dir, "photo-$index.gif")
                if (rawFile.renameTo(gifFile) && gifFile.isFile && gifFile.length() > 0L) {
                    resolved.add(gifFile.absolutePath)
                } else if (rawFile.isFile && rawFile.length() > 0L) {
                    resolved.add(rawFile.absolutePath)
                }
                continue
            }
            val jpgFile = File(dir, "photo-$index.jpg")
            val isLosslessCandidate = mime == "image/jpeg" || mime == "image/png" || rawExt == "jpg" || rawExt == "jpeg" || rawExt == "png"
            val outcome = normalizeImageFileToJpeg(
                srcFile = rawFile,
                dstFile = jpgFile,
                maxLongEdge = 2048,
                quality = 85,
                keepOriginalIfSmall = isLosslessCandidate
            )
            when (outcome) {
                NormalizeOutcome.WRITTEN_JPEG -> {
                    rawFile.delete()
                    if (jpgFile.isFile && jpgFile.length() > 0L) {
                        resolved.add(jpgFile.absolutePath)
                    }
                }
                NormalizeOutcome.KEPT_ORIGINAL, NormalizeOutcome.FAILED -> {
                    jpgFile.delete()
                    if (rawFile.isFile && rawFile.length() > 0L) {
                        resolved.add(rawFile.absolutePath)
                    }
                }
            }
        }
        return resolved
    }

    private enum class NormalizeOutcome {
        WRITTEN_JPEG,
        KEPT_ORIGINAL,
        FAILED
    }

    private fun normalizeImageFileToJpeg(
        srcFile: File,
        dstFile: File,
        maxLongEdge: Int,
        quality: Int,
        keepOriginalIfSmall: Boolean
    ): NormalizeOutcome {
        if (!srcFile.isFile || srcFile.length() <= 0L) return NormalizeOutcome.FAILED
        val orientation = runCatching<Int> {
            ExifInterface(srcFile.absolutePath).getAttributeInt(
                ExifInterface.TAG_ORIENTATION,
                ExifInterface.ORIENTATION_NORMAL
            )
        }.getOrDefault(ExifInterface.ORIENTATION_NORMAL)

        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        runCatching { BitmapFactory.decodeFile(srcFile.absolutePath, bounds) }
        val origW = bounds.outWidth
        val origH = bounds.outHeight
        if (origW <= 0 || origH <= 0) return NormalizeOutcome.FAILED

        val origLongEdge = maxOf(origW, origH)
        if (keepOriginalIfSmall &&
            orientation == ExifInterface.ORIENTATION_NORMAL &&
            origLongEdge <= maxLongEdge &&
            srcFile.length() <= 8L * 1024L * 1024L
        ) {
            return NormalizeOutcome.KEPT_ORIGINAL
        }

        var sampleSize = 1
        while (origLongEdge / (sampleSize * 2) >= maxLongEdge) {
            sampleSize *= 2
        }
        val decodeOpts = BitmapFactory.Options().apply { inSampleSize = sampleSize }
        val decoded = runCatching<Bitmap?> {
            BitmapFactory.decodeFile(srcFile.absolutePath, decodeOpts)
        }.getOrNull() ?: return NormalizeOutcome.FAILED

        var transformed: Bitmap? = null
        val tmpFile = File(dstFile.parentFile, "${dstFile.name}.tmp")
        try {
            val matrix = Matrix()
            when (orientation) {
                ExifInterface.ORIENTATION_ROTATE_90 -> matrix.postRotate(90f)
                ExifInterface.ORIENTATION_ROTATE_180 -> matrix.postRotate(180f)
                ExifInterface.ORIENTATION_ROTATE_270 -> matrix.postRotate(270f)
                ExifInterface.ORIENTATION_FLIP_HORIZONTAL -> matrix.postScale(-1f, 1f)
                ExifInterface.ORIENTATION_FLIP_VERTICAL -> matrix.postScale(1f, -1f)
                ExifInterface.ORIENTATION_TRANSPOSE -> {
                    matrix.postRotate(90f)
                    matrix.postScale(-1f, 1f)
                }
                ExifInterface.ORIENTATION_TRANSVERSE -> {
                    matrix.postRotate(270f)
                    matrix.postScale(-1f, 1f)
                }
            }
            val decodedLongEdge = maxOf(decoded.width, decoded.height)
            if (decodedLongEdge > maxLongEdge) {
                val scale = maxLongEdge.toFloat() / decodedLongEdge.toFloat()
                matrix.postScale(scale, scale)
            }
            val outBitmap = if (matrix.isIdentity) {
                decoded
            } else {
                Bitmap.createBitmap(decoded, 0, 0, decoded.width, decoded.height, matrix, true)
            }
            transformed = outBitmap
            val compressed = runCatching<Boolean> {
                tmpFile.outputStream().use { out ->
                    outBitmap.compress(Bitmap.CompressFormat.JPEG, quality, out)
                } && tmpFile.isFile && tmpFile.length() > 0L
            }.getOrDefault(false)
            if (!compressed) {
                tmpFile.delete()
                return NormalizeOutcome.FAILED
            }
            if (dstFile.exists() && !dstFile.delete()) {
                tmpFile.delete()
                return NormalizeOutcome.FAILED
            }
            if (!tmpFile.renameTo(dstFile)) {
                tmpFile.delete()
                return NormalizeOutcome.FAILED
            }
            return NormalizeOutcome.WRITTEN_JPEG
        } catch (_: Exception) {
            tmpFile.delete()
            return NormalizeOutcome.FAILED
        } finally {
            if (transformed != null && transformed !== decoded) {
                transformed.recycle()
            }
            decoded.recycle()
        }
    }

    private fun stageAndEmitDroppedUri(uri: Uri) {
        val context = PluginHost.context
        val resolver = context.contentResolver
        var name = ""
        resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { cursor ->
            if (cursor.moveToFirst()) {
                val idx = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                if (idx >= 0) name = cursor.getString(idx) ?: ""
            }
        }
        val mime = resolver.getType(uri) ?: ""
        if (name.isBlank()) {
            val ext = MimeTypeMap.getSingleton().getExtensionFromMimeType(mime)
            val prefix = if (mime.startsWith("image/")) "screenshot" else "file"
            name = "$prefix-${System.currentTimeMillis()}" + if (!ext.isNullOrBlank()) ".$ext" else ""
        }
        val maxBytes = (25L * 1024L * 1024L) + 1L
        val outFile = File(context.cacheDir, "mypeless-drop-${UUID.randomUUID()}-$name")
        try {
            resolver.openInputStream(uri)?.use { input ->
                outFile.outputStream().use { output ->
                    val buf = ByteArray(65536)
                    var total = 0L
                    while (total < maxBytes) {
                        val n = input.read(buf, 0, minOf(buf.size.toLong(), maxBytes - total).toInt())
                        if (n <= 0) break
                        output.write(buf, 0, n)
                        total += n
                    }
                }
            } ?: return
            PluginHost.emit("remoteinput", "droppedFile", JSONObject().put("path", outFile.absolutePath).put("name", name))
        } catch (_: Exception) {
            outFile.delete()
        }
    }

    private inner class Observer(original: Window.Callback) : Window.Callback by original {
        private val callback = original
        private val density = PluginHost.context.resources.displayMetrics.density
        private var lastX = 0.0
        private var lastY = 0.0
        private var scrolling = false
        private var tracking = false
        private var twoCooldown = false
        private var threeTracking = false
        private var threeDragging = false
        private var threeCooldown = false
        private var threeLastX = 0.0
        private var threeLastY = 0.0
        private var underlyingCanceled = false

        private fun cancelUnderlying(event: MotionEvent) {
            if (underlyingCanceled) return
            underlyingCanceled = true
            val cancelEvent = MotionEvent.obtain(event)
            cancelEvent.action = MotionEvent.ACTION_CANCEL
            callback.dispatchTouchEvent(cancelEvent)
            cancelEvent.recycle()
        }

        private fun centroid3(event: MotionEvent, action: Int): Pair<Double, Double> {
            val skip = if (action == MotionEvent.ACTION_POINTER_UP) event.actionIndex else -1
            var sumX = 0.0
            var sumY = 0.0
            var count = 0
            for (i in 0 until event.pointerCount) {
                if (i == skip) continue
                sumX += event.getX(i)
                sumY += event.getY(i)
                count++
                if (count == 3) break
            }
            if (count == 0) return Pair(0.0, 0.0)
            val denom = count.toDouble() * density
            return Pair(sumX / denom, sumY / denom)
        }

        override fun dispatchKeyEvent(event: KeyEvent): Boolean {
            if (volumeControlEnabled) {
                val code = event.keyCode
                if (code == KeyEvent.KEYCODE_VOLUME_UP || code == KeyEvent.KEYCODE_VOLUME_DOWN) {
                    when (event.action) {
                        KeyEvent.ACTION_DOWN -> {
                            val action = if (code == KeyEvent.KEYCODE_VOLUME_UP) "volume-up" else "volume-down"
                            PluginHost.emit("remoteinput", "volumeKey", JSONObject().put("action", action))
                            return true
                        }
                        KeyEvent.ACTION_UP -> return true
                    }
                }
            }
            return callback.dispatchKeyEvent(event)
        }

        private val remoteTouch = ::dispatchRemoteTouch

        override fun dispatchTouchEvent(event: MotionEvent): Boolean =
            embeddedKeyboard.dispatchPointers(event, remoteTouch)

        private fun dispatchRemoteTouch(event: MotionEvent): Boolean {
            val action = event.actionMasked
            val activeCount = when (action) {
                MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> 0
                MotionEvent.ACTION_POINTER_UP -> event.pointerCount - 1
                else -> event.pointerCount
            }

            if (action == MotionEvent.ACTION_DOWN) {
                underlyingCanceled = false
                threeCooldown = false
                twoCooldown = false
                tracking = false
                scrolling = false
                threeTracking = false
                threeDragging = false
            }

            if (activeCount >= 3 && event.pointerCount >= 3) {
                if (tracking) {
                    PluginHost.emit("remoteinput", "two", JSONObject().put("phase", "cancel"))
                }
                tracking = false
                scrolling = false
                twoCooldown = false
                threeCooldown = false
                val (cx, cy) = centroid3(event, action)
                if (!threeTracking) {
                    cancelUnderlying(event)
                    threeTracking = true
                    threeDragging = true
                    threeLastX = cx
                    threeLastY = cy
                    PluginHost.emit("remoteinput", "three", JSONObject().put("phase", "begin"))
                } else if (action == MotionEvent.ACTION_POINTER_DOWN || action == MotionEvent.ACTION_POINTER_UP) {
                    threeLastX = cx
                    threeLastY = cy
                } else if (action == MotionEvent.ACTION_MOVE) {
                    val dx = cx - threeLastX
                    val dy = cy - threeLastY
                    threeLastX = cx
                    threeLastY = cy
                    if (hypot(dx, dy) <= 80.0 && (dx != 0.0 || dy != 0.0)) {
                        PluginHost.emit("remoteinput", "three", JSONObject().put("phase", "move").put("dx", dx).put("dy", dy))
                    }
                }
                return true
            }

            if (threeTracking || threeDragging) {
                val wasDragging = threeDragging
                if (wasDragging) {
                    PluginHost.emit("remoteinput", "three", JSONObject().put("phase", "end"))
                }
                threeTracking = false
                threeDragging = false
                tracking = false
                scrolling = false
                twoCooldown = false
                threeCooldown = activeCount > 0
                if (activeCount == 0) underlyingCanceled = false
                return true
            }

            if (threeCooldown) {
                if (activeCount == 0) {
                    threeCooldown = false
                    underlyingCanceled = false
                }
                return true
            }

            if (twoCooldown) {
                if (activeCount == 0) {
                    twoCooldown = false
                    underlyingCanceled = false
                }
                return true
            }

            if (event.pointerCount == 2) {
                val x0 = event.getX(0).toDouble() / density
                val y0 = event.getY(0).toDouble() / density
                val x1 = event.getX(1).toDouble() / density
                val y1 = event.getY(1).toDouble() / density
                val centerX = (x0 + x1) * 0.5
                val centerY = (y0 + y1) * 0.5
                val spread = hypot(x1 - x0, y1 - y0)
                when (action) {
                    MotionEvent.ACTION_POINTER_DOWN -> {
                        cancelUnderlying(event)
                        tracking = true
                        scrolling = false
                        lastX = centerX
                        lastY = centerY
                        PluginHost.emit(
                            "remoteinput",
                            "two",
                            JSONObject()
                                .put("phase", "begin")
                                .put("cx", centerX)
                                .put("cy", centerY)
                                .put("spread", spread)
                        )
                        return true
                    }
                    MotionEvent.ACTION_MOVE -> {
                        if (tracking) {
                            lastX = centerX
                            lastY = centerY
                            PluginHost.emit(
                                "remoteinput",
                                "two",
                                JSONObject()
                                    .put("phase", "move")
                                    .put("cx", centerX)
                                    .put("cy", centerY)
                                    .put("spread", spread)
                            )
                        }
                        return true
                    }
                    MotionEvent.ACTION_POINTER_UP -> {
                        if (tracking) {
                            PluginHost.emit("remoteinput", "two", JSONObject().put("phase", "end"))
                        }
                        tracking = false
                        scrolling = false
                        twoCooldown = activeCount > 0
                        if (activeCount == 0) underlyingCanceled = false
                        return true
                    }
                    MotionEvent.ACTION_CANCEL -> {
                        if (tracking) {
                            PluginHost.emit("remoteinput", "two", JSONObject().put("phase", "cancel"))
                        }
                        tracking = false
                        scrolling = false
                        underlyingCanceled = false
                        return true
                    }
                }
            } else {
                if (tracking) {
                    PluginHost.emit("remoteinput", "two", JSONObject().put("phase", "end"))
                }
                tracking = false
                scrolling = false
            }
            return callback.dispatchTouchEvent(event)
        }
    }

    private fun isAudioSilenced(audio: AudioRecord, configs: List<AudioRecordingConfiguration>?): Boolean? {
        if (Build.VERSION.SDK_INT < 29) return false
        val matched = configs?.firstOrNull { it.clientAudioSessionId == audio.audioSessionId }
        if (matched != null) return matched.isClientSilenced
        return audio.activeRecordingConfiguration?.isClientSilenced
    }

    private fun applySilencedState(audio: AudioRecord, silenced: Boolean, force: Boolean = false) {
        val prev: Boolean?
        synchronized(micStateLock) {
            if (recorder !== audio) return
            prev = lastSilenced
            if (!force && prev == silenced) return
            lastSilenced = silenced
            clientSilenced = silenced
        }
        val ready = !silenced
        runOnMain { HandsetSensors.captureReady(ready) }
        if (recorder !== audio) return
        if (silenced) {
            Log.w("Mypeless", "AudioRecord silenced by system (session=${audio.audioSessionId})")
            PluginHost.emit(
                "remoteinput",
                "micState",
                JSONObject().put("ready", false).put("reason", "silenced").put("silenced", true)
            )
        } else {
            recoveryAttemptCount = 0
            lastRecoveryFailureAtMs = 0L
            if (prev == true) {
                Log.i("Mypeless", "AudioRecord unsilenced (session=${audio.audioSessionId})")
            }
            if (micClickElapsedMs > 0L) {
                val micLiveMs = SystemClock.elapsedRealtime() - micClickElapsedMs
                Log.i("MypelessMicTiming", "scenario=$micTimingScenario micLive=${micLiveMs}ms")
            }
            PluginHost.emit("remoteinput", "micState", JSONObject().put("ready", true).put("reason", "live"))
        }
    }

    private fun currentRecoveryCooldownMs(): Long {
        if (recoveryAttemptCount <= 0) return 0L
        val idx = (recoveryAttemptCount - 1).coerceAtMost(MIC_RECOVERY_BACKOFF_MS.lastIndex)
        return MIC_RECOVERY_BACKOFF_MS[idx]
    }

    private fun detectMicScenario(warm: Boolean): String {
        val am = PluginHost.context.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
        if (am != null) {
            val isBluetooth = if (Build.VERSION.SDK_INT >= 23) {
                am.getDevices(AudioManager.GET_DEVICES_OUTPUTS or AudioManager.GET_DEVICES_INPUTS).any {
                    it.type == android.media.AudioDeviceInfo.TYPE_BLUETOOTH_SCO ||
                        it.type == android.media.AudioDeviceInfo.TYPE_BLUETOOTH_A2DP ||
                        (Build.VERSION.SDK_INT >= 31 && it.type == android.media.AudioDeviceInfo.TYPE_BLE_HEADSET)
                }
            } else {
                false
            }
            if (isBluetooth) return "bluetooth"
        }
        return if (warm) "warm" else "cold"
    }

    private fun maybeRecoverMicOnForeground(source: String) {
        if (!wantRecording) return
        val needsServiceUpgrade = keepAlive && !KeepAliveService.actualMic
        val needsRecorder = recorder == null || clientSilenced
        if (!needsServiceUpgrade && !needsRecorder) return
        val cooldown = currentRecoveryCooldownMs()
        if (cooldown > 0L) {
            val now = SystemClock.elapsedRealtime()
            val prev = lastRecoveryFailureAtMs
            if (prev != 0L && now - prev < cooldown) return
        }
        micQueue.execute {
            recoverMicLocked(source)
        }
    }

    private fun recoverMicLocked(source: String) {
        if (!wantRecording) return
        val needsServiceUpgrade = keepAlive && !KeepAliveService.actualMic
        val needsRecorder = recorder == null || clientSilenced
        if (!needsServiceUpgrade && !needsRecorder) return
        val cooldown = currentRecoveryCooldownMs()
        if (cooldown > 0L) {
            val now = SystemClock.elapsedRealtime()
            val prev = lastRecoveryFailureAtMs
            if (prev != 0L && now - prev < cooldown) return
        }
        val clickMs = SystemClock.elapsedRealtime()
        val hadSilenced = clientSilenced
        val hadRecorder = recorder != null
        val hadActualMic = KeepAliveService.actualMic
        try {
            val fgsSeq = if (keepAlive && !KeepAliveService.actualMic) {
                val seqBefore = KeepAliveService.currentApplySeq()
                updateService(wantMic = true, waitForApply = false)
                seqBefore
            } else {
                null
            }
            val shouldRebuildRecorder = recorder == null || clientSilenced ||
                (hadRecorder && keepAlive && !hadActualMic && (KeepAliveService.actualMic || fgsSeq != null))
            if (shouldRebuildRecorder) {
                Log.i(
                    "Mypeless",
                    "Recovering AudioRecord on foreground (source=$source, attempt=${recoveryAttemptCount + 1}, hadRecorder=$hadRecorder, silenced=$hadSilenced, prevMicFgs=$hadActualMic, nowMicFgs=${KeepAliveService.actualMic})"
                )
                stopLocked(emitClosed = false, resetWant = false)
                startLocked(clickMs = clickMs, awaitFgsSeq = fgsSeq)
            } else if (fgsSeq != null) {
                KeepAliveService.awaitApplied(fgsSeq, SERVICE_APPLY_WAIT_MS)
                if (hadActualMic != KeepAliveService.actualMic) {
                    Log.i(
                        "Mypeless",
                        "KeepAliveService microphone FGS updated on foreground (source=$source, nowMicFgs=${KeepAliveService.actualMic})"
                    )
                }
            }
            if (clientSilenced) {
                recoveryAttemptCount++
                lastRecoveryFailureAtMs = SystemClock.elapsedRealtime()
            } else {
                recoveryAttemptCount = 0
                lastRecoveryFailureAtMs = 0L
            }
        } catch (e: Exception) {
            recoveryAttemptCount++
            lastRecoveryFailureAtMs = SystemClock.elapsedRealtime()
            Log.w("Mypeless", "AudioRecord foreground recovery failed (source=$source, attempt=$recoveryAttemptCount): ${e.javaClass.simpleName}")
            stopLocked(emitClosed = true, resetWant = false)
        }
    }

    private fun stopLocked(emitClosed: Boolean = true, resetWant: Boolean = true) {
        val audio: AudioRecord?
        val callback: AudioManager.AudioRecordingCallback?
        synchronized(micStateLock) {
            if (resetWant) {
                wantRecording = false
                recoveryAttemptCount = 0
                lastRecoveryFailureAtMs = 0L
                micClickElapsedMs = 0L
                micFirstPCMLogged = false
            }
            audio = recorder
            recorder = null
            callback = captureCallback
            captureCallback = null
            clientSilenced = false
            lastSilenced = null
        }
        if (audio == null) return
        runOnMain { HandsetSensors.captureReady(false) }
        if (Build.VERSION.SDK_INT >= 29) {
            callback?.let { runCatching { audio.unregisterAudioRecordingCallback(it) } }
        }
        runCatching { audio.stop() }
        audio.release()
        if (emitClosed) {
            PluginHost.emit("remoteinput", "micState", JSONObject().put("ready", false).put("reason", "closed"))
        }
    }

    private fun startLocked(clickMs: Long = SystemClock.elapsedRealtime(), awaitFgsSeq: Long? = null) {
        if (recorder != null) return
        val scenario = detectMicScenario(warm = KeepAliveService.actualMic || !keepAlive)
        micClickElapsedMs = clickMs
        micTimingScenario = scenario
        micFirstPCMLogged = false
        val channels = AudioFormat.CHANNEL_IN_MONO
        val format = AudioFormat.ENCODING_PCM_16BIT
        // Construct AudioRecord in parallel with any pending KeepAliveService microphone FGS upgrade.
        val size = AudioRecord.getMinBufferSize(16000, channels, format)
        val audio = AudioRecord(MediaRecorder.AudioSource.VOICE_RECOGNITION, 16000, channels, format, maxOf(size, 2560))
        synchronized(micStateLock) {
            recorder = audio
            clientSilenced = false
            lastSilenced = null
        }
        if (Build.VERSION.SDK_INT >= 29) {
            // Android can leave the recorder running but silence its input during calls or background starts.
            val callback = object : AudioManager.AudioRecordingCallback() {
                override fun onRecordingConfigChanged(configs: MutableList<AudioRecordingConfiguration>) {
                    if (recorder !== audio) return
                    val silenced = isAudioSilenced(audio, configs) ?: return
                    applySilencedState(audio, silenced)
                }
            }
            runCatching {
                audio.registerAudioRecordingCallback(PluginHost.context.mainExecutor, callback)
                captureCallback = callback
            }
        }
        // Preserve Android silenced-FGS ordering: wait only for remaining FGS apply budget after AudioRecord init.
        if (awaitFgsSeq != null && !KeepAliveService.actualMic && Looper.myLooper() != Looper.getMainLooper()) {
            val spent = SystemClock.elapsedRealtime() - clickMs
            val remaining = (SERVICE_APPLY_WAIT_MS - spent).coerceAtLeast(0L)
            if (remaining > 0L) {
                KeepAliveService.awaitApplied(awaitFgsSeq, remaining)
            }
        }
        val sessionActiveMs = SystemClock.elapsedRealtime() - clickMs
        audio.startRecording()
        check(audio.recordingState == AudioRecord.RECORDSTATE_RECORDING)
        val recordStartedMs = SystemClock.elapsedRealtime() - clickMs
        Log.i(
            "MypelessMicTiming",
            "scenario=$scenario click=0ms sessionActive=${sessionActiveMs}ms recordStarted=${recordStartedMs}ms fgsMic=${KeepAliveService.actualMic}"
        )
        val initialSilenced = Build.VERSION.SDK_INT >= 29 && audio.activeRecordingConfiguration?.isClientSilenced == true
        applySilencedState(audio, initialSilenced, force = true)
        Thread {
            val data = ByteArray(640)
            while (recorder === audio) {
                val count = try {
                    audio.read(data, 0, data.size)
                } catch (_: RuntimeException) {
                    -1
                }
                if (count <= 0 || recorder !== audio) break
                if (clientSilenced) continue
                if (!micFirstPCMLogged && micClickElapsedMs > 0L) {
                    micFirstPCMLogged = true
                    val firstPCMMs = SystemClock.elapsedRealtime() - micClickElapsedMs
                    Log.i("MypelessMicTiming", "scenario=$scenario firstPCM=${firstPCMMs}ms")
                }
                val encoded = Base64.encodeToString(data, 0, count, Base64.NO_WRAP)
                PluginHost.emit("remoteinput", "pcm", JSONObject().put("data", encoded))
            }
            micQueue.execute {
                if (recorder === audio) {
                    stopLocked(emitClosed = true, resetWant = false)
                    runOnMain { HandsetSensors.serviceReady(false) }
                }
            }
        }.start()
    }
}
