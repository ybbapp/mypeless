package dev.mygo

import android.Manifest
import android.annotation.TargetApi
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.SharedPreferences
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.graphics.Color
import android.inputmethodservice.InputMethodService
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.provider.Settings
import android.text.TextUtils
import android.util.Size
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.view.WindowManager
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.ExtractedTextRequest
import android.view.inputmethod.InlineSuggestionsRequest
import android.view.inputmethod.InlineSuggestionsResponse
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import org.json.JSONObject
import java.util.concurrent.Executors
import kotlin.concurrent.thread

class MypelessIME : InputMethodService() {
    private val keyboardHost: IMEKeyboardHost = object : IMEKeyboardHost {
        override val hostContext: Context get() = this@MypelessIME
        override val imeSession: PinyinSession get() = input.session
        override val currentEditorInfo: EditorInfo? get() = currentInputEditorInfo
        override fun imeTextBeforeCursor(maxChars: Int): String = input.textBeforeCursor(maxChars)?.toString().orEmpty()
        override fun imeType(text: String) {
            aiPredict.cancel()
            input.type(text)
        }
        override fun imeCommitDirect(text: String) {
            aiPredict.cancel()
            input.commitDirect(text)
        }
        override fun imeReplaceTrailingSpaceWithPeriod(): Boolean = input.replaceTrailingSpaceWithPeriod()
        override fun imeBackspace() {
            aiPredict.cancel()
            cachedPolishHasContext = null
            input.backspace()
        }
        override fun imeReturnKey() {
            aiPredict.cancel()
            cachedPolishHasContext = false
            input.returnKey()
        }
        override fun imeToggleLanguage(onAfter: () -> Unit) {
            aiPredict.cancel()
            input.toggle(onAfter)
        }
        override fun imeSettle(onAfter: () -> Unit) = input.settle(onAfter)
        override fun imeApplyEnglishSuggestion(item: Candidate) = input.applyEnglishSuggestion(item)
        override fun onCandidatePicked(item: Candidate) = this@MypelessIME.onCandidatePicked(item)
        override fun setCandidateExpanded(expanded: Boolean) = this@MypelessIME.setCandidateExpanded(expanded)
        override fun moveCursorByDpad(dir: Int): Boolean = this@MypelessIME.moveCursorByDpad(dir)
        override fun showSystemImePicker() = this@MypelessIME.showSystemImePicker()
        override fun onUserTypingKey() = this@MypelessIME.onUserTypingKey()
        override fun dismissVoiceRevertOffer(refresh: Boolean) = this@MypelessIME.dismissVoiceRevertOffer(refresh)
        override fun onTrackpadStateChanged(active: Boolean) = this@MypelessIME.onTrackpadStateChanged(active)
        override fun setOneHandedMode(mode: OneHandedMode) = this@MypelessIME.setOneHandedMode(mode)
        override fun refreshTopStrip() = this@MypelessIME.refreshTopStrip()
        override fun onDismissSuggestionsOrDrawer() = this@MypelessIME.onDismissSuggestionsOrDrawer()
        override fun cancelVoiceAndReturn() = this@MypelessIME.cancelVoiceAndReturn()
        override fun returnToTyping() = this@MypelessIME.returnToTyping()
        override fun toggleDrawerHostPicker() = this@MypelessIME.toggleDrawerHostPicker()
        override fun openMainAppSettings() = this@MypelessIME.openMainAppSettings()
        override fun triggerVoice() = this@MypelessIME.triggerVoice()
        override fun toggleDrawer() = this@MypelessIME.toggleDrawer()
        override fun pasteSyncedClipboard() = this@MypelessIME.pasteSyncedClipboard()
        override fun pasteQuickClipboard() = this@MypelessIME.pasteQuickClipboard()
        override fun pasteQuickClipboardLink() = this@MypelessIME.pasteQuickClipboardLink()
        override fun dismissSyncedClipboard() = this@MypelessIME.dismissSyncedClipboard()
        override fun dismissQuickClipboard() = this@MypelessIME.dismissQuickClipboard()
        override fun revertPolishedToRaw() = this@MypelessIME.revertPolishedToRaw()
        override fun triggerPolish() = this@MypelessIME.triggerPolish()
    }
    companion object {
        private const val CLIP_TTL_MS = 5 * 60 * 1000L
        private const val CLIP_MAX_CHARS = 65536
        private const val EXTRA_IS_SENSITIVE = "android.content.extra.IS_SENSITIVE"
        private const val SELF_COMPOSING_GUARD_MS = 350L
    }

    internal val input: PinyinInput = PinyinInput(this) {
        if (::keyboard.isInitialized) {
            syncCandidateAndTopStrip()
        }
    }

    private val main = Handler(Looper.getMainLooper())
    private var voiceTapElapsedMs = 0L
    private var voiceLiveLogged = false
    private val probes = Executors.newFixedThreadPool(8)
    private val contextAssocWorker = Executors.newSingleThreadExecutor()
    private val lexiconWorker = Executors.newSingleThreadExecutor()
    private val aiPredictWorker = Executors.newSingleThreadExecutor { r ->
        Thread(r, "mypeless-ai-predict").apply { isDaemon = true }
    }
    private val aiPredict = AIPredictController(
        scheduler = { delayMs, task ->
            main.postDelayed(task, delayMs)
            val cancel: () -> Unit = { main.removeCallbacks(task) }
            cancel
        },
        fetcher = { request, onResult ->
            val route = (activeRoute ?: target())?.takeIf { it.aiPredictSupported }
            val cancelHandle = ComputeCancelHandle()
            val submitted = runCatching {
                aiPredictWorker.execute {
                    if (cancelHandle.cancelled) return@execute
                    val text = runCatching {
                        predictIMECandidate(
                            directRoute = route,
                            request = request,
                            cancelHandle = cancelHandle,
                            timeoutMs = AIPredictPolicy.REQUEST_TIMEOUT_MS
                        )
                    }.getOrNull()
                    if (!cancelHandle.cancelled) {
                        main.post { onResult(text) }
                    }
                }
            }.isSuccess
            if (!submitted) {
                main.post { onResult(null) }
            }
            val cancel: () -> Unit = { cancelHandle.cancel() }
            cancel
        },
        nowMs = { SystemClock.uptimeMillis() }
    )
    @Volatile private var userLexicon: UserLexiconStore? = null

    private fun ensureUserLexiconOnBackground(): UserLexiconStore {
        userLexicon?.let { return it }
        val created = UserLexiconStore(noBackupFilesDir)
        synchronized(this) {
            userLexicon?.let { return it }
            userLexicon = created
            return created
        }
    }

    private fun extraAssociationsFor(contextTail: String, limit: Int): List<String> {
        if (contextTail.isEmpty() || limit <= 0 || input.session.secure) return emptyList()
        val merged = LinkedHashSet<String>(limit)
        userLexicon?.associations(contextTail, limit)?.let { merged.addAll(it) }
        extraAssociationHook?.invoke(contextTail, limit)?.let { merged.addAll(it) }
        return merged.take(limit)
    }
    private val contextAssocDecoder by lazy {
        val basePack = runCatching {
            assets.openFd("ime/base-zh.pack").use { fd ->
                java.io.FileInputStream(fd.fileDescriptor).use {
                    PinyinPack.map(it.channel, fd.startOffset, fd.length, personal = false, maxBytes = PinyinPack.BASE_LIMIT)
                }
            }
        }.getOrNull()
        val assocPack = runCatching {
            assets.openFd("ime/assoc-zh.pack").use { fd ->
                java.io.FileInputStream(fd.fileDescriptor).use {
                    AssocPack.map(it.channel, fd.startOffset, fd.length)
                }
            }
        }.getOrNull()
        PinyinDecoder(base = basePack, personal = null, domains = emptyList(), english = null, assoc = assocPack)
    }

    // Zero-conflict integration hooks for external personal lexicon / local learning units.
    internal var candidateBoostHook: ((raw: String, candidates: List<Candidate>, previous: String) -> List<Candidate>)? = null
    internal var extraAssociationHook: ((contextTail: String, limit: Int) -> List<String>)? = null
    internal var onWordCommittedHook: ((text: String, previous: String) -> Unit)? = null

    private var contextAssocGen = 0L
    private var contextAssociations: List<Candidate> = emptyList()
    private var lastContextAssocTail = ""
    private var dismissedContextAssocTail = ""
    private var preComposeContextTail = ""
    private var contextAssocTask: java.util.concurrent.Future<*>? = null
    private val prefs by lazy { getSharedPreferences("mypeless_ime_config", MODE_PRIVATE) }
    private val imePrefs by lazy { getSharedPreferences("mypeless_ime_prefs", MODE_PRIVATE) }
    private val clipboard by lazy { getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager }
    private val syncedClipboardStore by lazy { SyncedClipboardStore(noBackupFilesDir) }

    private lateinit var imeRoot: FrameLayout
    private lateinit var keyboard: IMEKeyboard
    private var imeInsets = ImeInsets(0, 0, 0)
    private var lastWindowInsets: WindowInsetsCompat? = null
    private var observedDecorView: View? = null
    private val imeInsetsLayoutListener = View.OnLayoutChangeListener { _, _, _, _, _, _, _, _, _ ->
        updateStandaloneImeInsets(lastWindowInsets)
    }
    private lateinit var preview: TextView
    private lateinit var scroll: ScrollView

    private var choice = ""
    private var activeHostID = ""
    private var hostSelectionMode = "followHost"
    private var lastDiscoveredConfigRevision = -1
    private var hasSyncedConfigOnce = false
    private var lastProxyReady = false
    private var routes = listOf<ComputeRoute>()
    private var online = listOf<ComputeRoute>()
    private var pending = 0
    @Volatile private var scan = 0

    private val configPrefListener = SharedPreferences.OnSharedPreferenceChangeListener { _, key ->
        if (key == "config" || key == "keyboardChoice") {
            main.post {
                val prevChoice = choice
                choice = prefs.getString("keyboardChoice", "").orEmpty()
                if (key == "keyboardChoice" || prevChoice != choice) {
                    discover()
                } else {
                    val rev = effectiveConfigRevision(readIMEConfigSnapshot(this@MypelessIME))
                    if (!hasSyncedConfigOnce || rev != lastDiscoveredConfigRevision || !HostComputeBridge.isProxyReady()) {
                        discover()
                    }
                }
            }
        }
    }

    private val hostBridgeListener = object : HostComputeBridge.Listener {
        override fun onConfigUpdated(config: JSONObject) {
            main.post {
                val isEmptyConfig = config.optString("ip").isEmpty() && (config.optJSONArray("hosts")?.length() ?: 0) == 0
                val nextActiveID = config.optString("activeHostID").lowercase()
                val rawRev = config.optInt("revision", -1)
                val nextRev = if (rawRev >= 0) rawRev else HostComputeBridge.configRevision
                val revChanged = isEmptyConfig ||
                    !hasSyncedConfigOnce ||
                    nextRev != lastDiscoveredConfigRevision ||
                    (nextActiveID.isNotEmpty() && nextActiveID != activeHostID)
                if (nextActiveID.isNotEmpty()) {
                    activeHostID = nextActiveID
                } else if (isEmptyConfig) {
                    activeHostID = ""
                }
                hostSelectionMode = config.optString("selectionMode").ifBlank { "followHost" }
                if (revChanged || !HostComputeBridge.isProxyReady()) {
                    discover()
                } else if (::keyboard.isInitialized) {
                    online = rankComputeRoutes(online, choice, activeHostID)
                    if (drawerVisible) renderDrawer()
                    refreshTopStrip()
                }
            }
        }

        override fun onHostStateUpdated(connected: Boolean, canProxy: Boolean, activeHostID: String) {
            main.post {
                val nextProxyReady = connected && canProxy
                val dropped = lastProxyReady && !nextProxyReady
                lastProxyReady = nextProxyReady
                if (activeHostID.isNotEmpty()) {
                    this@MypelessIME.activeHostID = activeHostID.lowercase()
                }
                if (dropped) {
                    discover()
                } else if (::keyboard.isInitialized) {
                    if (drawerVisible) renderDrawer()
                    refreshTopStrip()
                }
            }
        }
    }

    private enum class DrawerSubPage {
        GRID,
        HOSTS,
        CLIPBOARD
    }

    private var drawerVisible = false
    private var drawerSubPage = DrawerSubPage.GRID
    private var voiceVisible = false
    private var candidateExpanded = false
    private var voiceStatusText = ""
    private var oneHandedMode: OneHandedMode = OneHandedMode.NORMAL

    private var generation = 0
    private var recording: IMERecording? = null
    private var voiceCancelHandle: ComputeCancelHandle? = null
    private var busy = false
    private var listening = false
    private var permissionNeeded = false
    private var result = ""
    private var source: InputConnection? = null
    private var before = ""
    private var replace = false
    private var selected = false
    private var activeRoute: ComputeRoute? = null

    // Scheme B inline voice streaming state + post-polish revert offer
    private val voiceQueue = VoicePopQueue()
    private var voiceInlineMode = false
    private var voiceInlineDetached = false
    private var voiceComposingActive = false
    private var lastVoiceComposingText = ""
    private var voiceComposingConnection: InputConnection? = null
    private var voiceSharedMic = false
    private var voicePolishMode = false
    private var pendingPolishStyle = PolishStyle.NATURAL
    private var lastRevertPolishStyle = PolishStyle.NATURAL
    private var polishRawSource = ""
    private var autoApplyRepolish = false
    private var voiceDetachReason = ""
    private var voiceStageStartedAtMs = 0L
    private var voicePopScheduled = false
    private var voiceRevertOffer: VoiceRevertOffer? = null
    private var lastVoicePanelSignature = ""
    private var voiceMirrorLabel: TextView? = null
    private var voiceHeroLabel: TextView? = null
    private var voiceSubLabel: TextView? = null

    private val hasActiveVoiceFlow: Boolean
        get() = voiceVisible && (listening || busy || result.isNotEmpty())

    private val voicePopRunnable: Runnable = object : Runnable {
        override fun run() {
            voicePopScheduled = false
            if (!voiceVisible || (!busy && !listening)) return
            if (voiceQueue.step()) {
                pushVoiceCaptionToEditorOrPanel()
            }
            if (voiceQueue.hasPending) {
                voicePopScheduled = true
                main.postDelayed(this, voiceQueue.nextStepDelayMs())
            }
        }
    }

    private val voiceTimerRunnable: Runnable = object : Runnable {
        override fun run() {
            if (!voiceVisible || (!busy && !listening)) return
            refreshTopStrip()
            main.postDelayed(this, 250L)
        }
    }

    private val voiceRevertExpiryRunnable = Runnable {
        if (voiceRevertOffer != null) {
            voiceRevertOffer = null
            refreshTopStrip()
        }
    }

    // Current input field classification (recomputed per EditorInfo, never mutating preferChinese)
    private var currentProfile: InputFieldProfile = InputFieldProfile.classify(0)

    // Inline composing text tracking & onUpdateSelection self-edit protection
    private var composingActive = false
    private var lastComposingText = ""
    private var lastComposingCursor = -1
    private var composingConnection: InputConnection? = null
    private var selfComposingUntilMs = 0L
    private var cachedPolishHasContext: Boolean? = null

    internal fun markSelfComposingGuard() {
        selfComposingUntilMs = SystemClock.uptimeMillis() + SELF_COMPOSING_GUARD_MS
    }

    // Android 11+ (API 30+) Inline Autofill state with monotonic generation guard
    private var inlineSessionId = 0L
    private var inlineGeneration = 0L
    private var inlineViewsSessionId = -1L
    private var inlineViews: List<View> = emptyList()

    // Clipboard quick-paste state (anti-Android 12+ repeated Toast + Android 13 EXTRA_IS_SENSITIVE masking)
    private var syntheticClipSeq = 0L
    private var lastHandledClipKey = 0L
    private var cachedClipKey = 0L
    private var cachedClipTimeMs = 0L
    private var cachedClipText: String? = null
    private var cachedClipExtractedUrl: String? = null
    private var cachedClipSensitive = false
    private var clipPromptLabel: String? = null
    private var clipPromptExtractedUrl: String? = null
    private var clipPromptKey = 0L

    // Cross-device synced clipboard offer state (shared noBackupFilesDir/synced_clipboard.json)
    private var syncedClipOffer: SyncedClipboardStore.Item? = null
    private val syncedClipExpiryRunnable = Runnable {
        if (syncedClipOffer != null) {
            syncedClipOffer = null
            if (::keyboard.isInitialized) refreshTopStrip()
        }
    }
    private val syncedClipListener: () -> Unit = {
        main.post {
            if (::keyboard.isInitialized) {
                refreshSyncedClipboardOffer()
                refreshTopStrip()
            }
        }
    }

    private val clipListener = ClipboardManager.OnPrimaryClipChangedListener {
        syntheticClipSeq++
        if (::keyboard.isInitialized && !input.session.secure) {
            inspectClipboardForPrompt()
            if (drawerVisible && drawerSubPage == DrawerSubPage.GRID) {
                renderDrawer()
            }
            refreshTopStrip()
        }
    }

    override fun onCreate() {
        super.onCreate()
        runCatching { clipboard?.addPrimaryClipChangedListener(clipListener) }
        SyncedClipboardStore.addListener(syncedClipListener)
        runCatching { prefs.registerOnSharedPreferenceChangeListener(configPrefListener) }
        HostComputeBridge.addListener(hostBridgeListener)
        activeHostID = HostComputeBridge.activeHostID
        lastProxyReady = HostComputeBridge.isProxyReady()
        lexiconWorker.execute { ensureUserLexiconOnBackground() }
        // Wire lexicon boosting & associations strictly onto PinyinInput's worker thread so
        // the IME main thread never blocks on UserLexiconStore's FileChannel.lock()/fd.sync().
        input.transformCandidatesOnWorker = { raw, candidates, previous, gen, secure ->
            if (secure) {
                candidates
            } else {
                val boosted = userLexicon?.let { store ->
                    UserLexiconBridge.apply(store, raw, candidates, gen, secure = false)
                } ?: candidates
                candidateBoostHook?.invoke(raw, boosted, previous) ?: boosted
            }
        }
        input.extraAssociationsOnWorker = { prev, limit, secure ->
            if (secure || prev.isEmpty()) emptyList() else extraAssociationsFor(prev, limit)
        }
        input.session.onCommit = { committed ->
            val isSecure = input.session.secure
            val prev = committed.previous.ifEmpty { preComposeContextTail }
            preComposeContextTail = ""
            if (!isSecure) {
                val pinyin = committed.keys.ifEmpty { null }
                val prevCtx = prev.ifEmpty { null }
                lexiconWorker.execute {
                    ensureUserLexiconOnBackground().recordCommit(
                        text = committed.text,
                        pinyin = pinyin,
                        prevContext = prevCtx,
                        secure = false
                    )
                }
            }
            onWordCommittedHook?.invoke(committed.text, prev)
        }
    }

    private fun readKeyboardHeightPreset(): KeyboardHeightPreset =
        KeyboardHeightPreset.fromPref(imePrefs.getString("keyboardHeight", null))

    private fun createImeRoot(): FrameLayout {
        val root = object : FrameLayout(this@MypelessIME) {
            private val rootLoc = IntArray(2)
            private val surfaceLoc = IntArray(2)
            private var chinSnapActive = false
            private var chinSnapPointerId = -1

            override fun dispatchTouchEvent(ev: MotionEvent): Boolean {
                val action = ev.actionMasked
                if (action == MotionEvent.ACTION_DOWN) {
                    chinSnapActive = false
                    chinSnapPointerId = -1
                    if (::keyboard.isInitialized &&
                        keyboard.bodyMode == BodyMode.TYPING &&
                        keyboard.surface.visibility == View.VISIBLE &&
                        keyboard.surface.width > 0 &&
                        keyboard.surface.height > 0 &&
                        ev.x >= keyboard.left && ev.x < keyboard.right &&
                        IMELayoutSpec.shouldSnapBottomChinTouch(
                            isLandscape = keyboard.landscape,
                            paddingBottomPx = paddingBottom,
                            keyboardBottomPx = keyboard.bottom.toFloat(),
                            touchY = ev.y,
                            density = resources.displayMetrics.density
                        )
                    ) {
                        chinSnapActive = true
                        chinSnapPointerId = ev.getPointerId(0)
                        return forwardToSurface(ev, clampInitialDownY = true)
                    }
                } else if (chinSnapActive) {
                    val handled = if (::keyboard.isInitialized && keyboard.surface.width > 0 && keyboard.surface.height > 0) {
                        forwardToSurface(ev, clampInitialDownY = false)
                    } else {
                        super.dispatchTouchEvent(ev)
                    }
                    if (action == MotionEvent.ACTION_POINTER_UP && ev.getPointerId(ev.actionIndex) == chinSnapPointerId) {
                        chinSnapPointerId = -1
                    } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
                        chinSnapActive = false
                        chinSnapPointerId = -1
                    }
                    return handled
                }
                return super.dispatchTouchEvent(ev)
            }

            private fun forwardToSurface(ev: MotionEvent, clampInitialDownY: Boolean): Boolean {
                val surface = keyboard.surface
                getLocationInWindow(rootLoc)
                surface.getLocationInWindow(surfaceLoc)
                val offsetX = (surfaceLoc[0] - rootLoc[0]).toFloat()
                val offsetY = (surfaceLoc[1] - rootLoc[1]).toFloat()
                val surfaceMaxY = (surface.height - 1f).coerceAtLeast(0f)
                val count = ev.pointerCount
                val remapped = if (count == 1) {
                    val copy = MotionEvent.obtain(ev)
                    val targetDy = if (clampInitialDownY) surfaceMaxY - ev.y else -offsetY
                    copy.offsetLocation(-offsetX, targetDy)
                    copy
                } else {
                    val props = Array(count) { i ->
                        MotionEvent.PointerProperties().also { ev.getPointerProperties(i, it) }
                    }
                    val coords = Array(count) { i ->
                        MotionEvent.PointerCoords().also {
                            ev.getPointerCoords(i, it)
                            it.x -= offsetX
                            it.y -= offsetY
                            if (clampInitialDownY && props[i].id == chinSnapPointerId) {
                                it.y = surfaceMaxY
                            }
                        }
                    }
                    MotionEvent.obtain(
                        ev.downTime,
                        ev.eventTime,
                        ev.action,
                        count,
                        props,
                        coords,
                        ev.metaState,
                        ev.buttonState,
                        ev.xPrecision,
                        ev.yPrecision,
                        ev.deviceId,
                        ev.edgeFlags,
                        ev.source,
                        ev.flags
                    )
                }
                return try {
                    surface.dispatchTouchEvent(remapped)
                } finally {
                    remapped.recycle()
                }
            }
        }.apply {
            layoutDirection = View.LAYOUT_DIRECTION_LTR
        }
        // Attach on imeRoot inside mInputFrame (not decorView) so OEMs with
        // mImeDrawsImeNavBar=true that already consume navigationBars.bottom do not double-pad.
        ViewCompat.setOnApplyWindowInsetsListener(root) { _, insets ->
            lastWindowInsets = insets
            updateStandaloneImeInsets(insets)
            insets
        }
        root.addOnLayoutChangeListener(imeInsetsLayoutListener)
        return root
    }

    private fun ensureDecorLayoutListener() {
        val decor = window?.window?.decorView ?: return
        if (observedDecorView === decor) return
        observedDecorView?.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        observedDecorView = decor
        decor.addOnLayoutChangeListener(imeInsetsLayoutListener)
    }

    private fun updateStandaloneImeInsets(insets: WindowInsetsCompat?) {
        if (!::imeRoot.isInitialized) return
        if (insets != null) {
            lastWindowInsets = insets
        }
        ensureDecorLayoutListener()
        val resolved = insets ?: lastWindowInsets ?: ViewCompat.getRootWindowInsets(imeRoot)
        val nav = resolved?.getInsets(WindowInsetsCompat.Type.navigationBars())
        val navIgnoringVis = resolved?.getInsetsIgnoringVisibility(WindowInsetsCompat.Type.navigationBars())
        val cutout = resolved?.getInsets(WindowInsetsCompat.Type.displayCutout())
        val tappable = resolved?.getInsets(WindowInsetsCompat.Type.tappableElement())
        val mandatoryGesture = resolved?.getInsets(WindowInsetsCompat.Type.mandatorySystemGestures())

        val decor = window?.window?.decorView
        val parent = imeRoot.parent as? View
        val consumedByHostBottomPx = if (decor != null && parent != null && decor.height > 0 && parent.height > 0) {
            val parentLoc = IntArray(2)
            parent.getLocationInWindow(parentLoc)
            val parentBottomInWindow = parentLoc[1] + parent.height
            (decor.height - parentBottomInWindow).coerceAtLeast(0)
        } else {
            0
        }
        val isLandscape = if (::keyboard.isInitialized) {
            keyboard.landscape
        } else {
            resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE
        }
        val next = IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = nav?.left ?: 0,
            navRightPx = nav?.right ?: 0,
            navBottomPx = nav?.bottom ?: 0,
            navIgnoringVisBottomPx = navIgnoringVis?.bottom ?: 0,
            cutoutLeftPx = cutout?.left ?: 0,
            cutoutRightPx = cutout?.right ?: 0,
            cutoutBottomPx = cutout?.bottom ?: 0,
            tappableBottomPx = tappable?.bottom ?: 0,
            mandatoryGestureBottomPx = mandatoryGesture?.bottom ?: 0,
            consumedByHostBottomPx = consumedByHostBottomPx,
            isLandscape = isLandscape,
            density = resources.displayMetrics.density
        )
        if (next != imeInsets) {
            applyImeInsets(next)
        }
    }

    private fun applyImeInsets(next: ImeInsets) {
        if (!::imeRoot.isInitialized) return
        imeInsets = next
        if (imeRoot.paddingLeft != next.left ||
            imeRoot.paddingTop != 0 ||
            imeRoot.paddingRight != next.right ||
            imeRoot.paddingBottom != next.bottom
        ) {
            imeRoot.setPadding(next.left, 0, next.right, next.bottom)
        }
        syncImeRootLayout()
    }

    private fun syncImeRootLayout() {
        if (!::imeRoot.isInitialized || !::keyboard.isInitialized) return
        imeRoot.setBackgroundColor(keyboard.canvasBg)
        val kbH = keyboard.currentHeightPx
        val kbLp = keyboard.layoutParams as? FrameLayout.LayoutParams
        if (kbLp == null) {
            keyboard.layoutParams = FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                kbH,
                Gravity.TOP
            )
        } else if (kbLp.height != kbH || kbLp.gravity != Gravity.TOP || kbLp.width != ViewGroup.LayoutParams.MATCH_PARENT) {
            kbLp.width = ViewGroup.LayoutParams.MATCH_PARENT
            kbLp.height = kbH
            kbLp.gravity = Gravity.TOP
            keyboard.layoutParams = kbLp
        }
        val totalH = kbH + imeInsets.bottom
        val rootLp = imeRoot.layoutParams
        if (rootLp == null) {
            imeRoot.layoutParams = FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                totalH
            )
        } else if (rootLp.height != totalH || rootLp.width != ViewGroup.LayoutParams.MATCH_PARENT) {
            rootLp.width = ViewGroup.LayoutParams.MATCH_PARENT
            rootLp.height = totalH
            imeRoot.layoutParams = rootLp
        }
    }

    private fun buildKeyboardInRoot(preset: KeyboardHeightPreset, freshRoot: Boolean) {
        if (::keyboard.isInitialized) {
            keyboard.onHeightChanged = null
            keyboard.cleanup()
        }
        if (!::imeRoot.isInitialized || freshRoot) {
            if (::imeRoot.isInitialized) {
                imeRoot.removeOnLayoutChangeListener(imeInsetsLayoutListener)
                imeRoot.removeAllViews()
            }
            imeRoot = createImeRoot()
        } else {
            imeRoot.removeAllViews()
        }
        keyboard = IMEKeyboard(keyboardHost, preset).apply {
            onHeightChanged = { syncImeRootLayout() }
            topStrip.candidateBar.onPreeditCursorTap = { displayOffset ->
                onPreeditCursorTap(displayOffset)
            }
            topStrip.onPolishWithStyle = { style -> triggerPolish(style) }
            topStrip.onRepolishWithStyle = { style -> repolishFromRevert(style) }
        }
        imeRoot.setBackgroundColor(keyboard.canvasBg)
        imeRoot.setPadding(imeInsets.left, 0, imeInsets.right, imeInsets.bottom)
        imeRoot.addView(
            keyboard,
            FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                keyboard.currentHeightPx,
                Gravity.TOP
            )
        )
        if (!freshRoot) {
            setInputView(imeRoot)
        }
        syncImeRootLayout()
        updateStandaloneImeInsets(lastWindowInsets)
        ViewCompat.requestApplyInsets(imeRoot)
    }

    private fun ensureKeyboardUpToDate(): Boolean {
        val desiredPreset = readKeyboardHeightPreset()
        val currentDark = (resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES
        val currentLandscape = resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE
        if (!::keyboard.isInitialized ||
            !::imeRoot.isInitialized ||
            keyboard.heightPreset != desiredPreset ||
            keyboard.dark != currentDark ||
            keyboard.landscape != currentLandscape
        ) {
            buildKeyboardInRoot(desiredPreset, freshRoot = false)
            return true
        }
        syncImeRootLayout()
        return false
    }

    private fun syncImeWindowSystemBars() {
        val win = window?.window ?: return
        ensureDecorLayoutListener()
        val dark = if (::keyboard.isInitialized) {
            keyboard.dark
        } else {
            (resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES
        }
        val navColor = if (::keyboard.isInitialized) {
            keyboard.canvasBg
        } else {
            Color.parseColor(if (dark) "#0E1219" else "#ECEFF4")
        }
        if (::imeRoot.isInitialized) {
            imeRoot.setBackgroundColor(navColor)
        }
        runCatching {
            if (Build.VERSION.SDK_INT < Build.VERSION_CODES.VANILLA_ICE_CREAM) {
                win.addFlags(WindowManager.LayoutParams.FLAG_DRAWS_SYSTEM_BAR_BACKGROUNDS)
                @Suppress("DEPRECATION")
                win.clearFlags(WindowManager.LayoutParams.FLAG_TRANSLUCENT_NAVIGATION)
                @Suppress("DEPRECATION")
                win.navigationBarColor = navColor
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                    @Suppress("DEPRECATION")
                    win.navigationBarDividerColor = Color.TRANSPARENT
                }
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                win.isNavigationBarContrastEnforced = false
            }
            WindowCompat.getInsetsController(win, win.decorView).isAppearanceLightNavigationBars = !dark
        }
    }

    override fun onCreateInputView(): View {
        buildKeyboardInRoot(readKeyboardHeightPreset(), freshRoot = true)
        syncImeWindowSystemBars()
        return imeRoot
    }

    override fun onWindowShown() {
        super.onWindowShown()
        syncImeWindowSystemBars()
        if (::imeRoot.isInitialized) {
            updateStandaloneImeInsets(lastWindowInsets)
            ViewCompat.requestApplyInsets(imeRoot)
        }
    }

    override fun onConfigurationChanged(newConfig: Configuration) {
        super.onConfigurationChanged(newConfig)
        if (!::keyboard.isInitialized) {
            syncImeWindowSystemBars()
            return
        }
        val rebuilt = ensureKeyboardUpToDate()
        if (rebuilt) {
            currentInputEditorInfo?.let { keyboard.reset(it, currentProfile, oneHandedMode) }
            keyboard.setSecureCollapsed(
                IMELayoutSpec.shouldCollapseTopStrip(input.session.secure, inlineViews.isNotEmpty())
            )
            when {
                voiceVisible -> {
                    keyboard.setBodyMode(BodyMode.VOICE)
                    lastVoicePanelSignature = ""
                    renderVoicePanel()
                }
                drawerVisible -> {
                    keyboard.setBodyMode(BodyMode.DRAWER)
                    renderDrawer()
                }
                candidateExpanded -> {
                    keyboard.setBodyMode(BodyMode.CANDIDATE_GRID)
                }
                else -> {
                    keyboard.setBodyMode(BodyMode.TYPING)
                }
            }
            refreshTopStrip()
        }
        syncImeWindowSystemBars()
        if (::imeRoot.isInitialized) {
            updateStandaloneImeInsets(lastWindowInsets)
            ViewCompat.requestApplyInsets(imeRoot)
        }
    }

    override fun onEvaluateFullscreenMode(): Boolean = false

    override fun onComputeInsets(outInsets: Insets) {
        super.onComputeInsets(outInsets)
        if (!::keyboard.isInitialized || isFullscreenMode) return
        val decor = window?.window?.decorView ?: return
        val decorH = decor.height
        if (decorH <= 0 || !keyboard.isShown || keyboard.height <= 0) return
        val loc = IntArray(2)
        keyboard.getLocationInWindow(loc)
        val top = IMELayoutSpec.computeContentTopInset(
            decorHeightPx = decorH,
            keyboardTopInWindowPx = loc[1],
            keyboardMeasuredHeightPx = keyboard.height,
            expectedHeightPx = keyboard.currentHeightPx
        )
        outInsets.contentTopInsets = top
        outInsets.visibleTopInsets = top
        outInsets.touchableInsets = Insets.TOUCHABLE_INSETS_VISIBLE
        outInsets.touchableRegion.setEmpty()
    }

    override fun onStartInput(info: EditorInfo, restarting: Boolean) {
        super.onStartInput(info, restarting)
        // Switching to a new input field: reset local composing flags only, never pollute the new editor.
        aiPredict.cancel()
        cachedPolishHasContext = null
        resetComposingTracking()
        clearContextAssociations(clearDismissed = true)
        dismissVoiceRevertOffer(refresh = false)
        inlineSessionId++
        clearInlineSuggestions(refresh = false)
        observedDecorView?.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        observedDecorView = null
        if (::imeRoot.isInitialized) {
            imeRoot.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        }
        lastWindowInsets = null
        currentProfile = InputFieldProfile.classify(info.inputType)
        if (currentProfile.secure) {
            aiPredict.clearCache()
            clearSensitiveClipCache()
        }
        val preserveVoice = hasActiveVoiceFlow && !currentProfile.secure
        if (preserveVoice) {
            // Safely detach inline composing when field changes so we never write to the new editor.
            if (!restarting || currentInputConnection !== source) {
                voiceInlineDetached = true
                if (voiceDetachReason.isEmpty()) voiceDetachReason = "已切换输入框"
                voiceComposingActive = false
                lastVoiceComposingText = ""
                voiceComposingConnection = null
                source = null
            }
        } else {
            clearSession()
        }
        input.start(info, currentProfile)
        if (preserveVoice) {
            input.session.beginVoice()
        }
    }

    @TargetApi(Build.VERSION_CODES.R)
    override fun onCreateInlineSuggestionsRequest(uiExtras: Bundle): InlineSuggestionsRequest? {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return null
        val isSecure = currentInputEditorInfo?.let { InputFieldProfile.classify(it.inputType).secure }
            ?: currentProfile.secure
        return InlineAutofillSpec.createRequest(this, uiExtras, secure = isSecure)
    }

    @TargetApi(Build.VERSION_CODES.R)
    override fun onInlineSuggestionsResponse(response: InlineSuggestionsResponse): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return false
        val gen = ++inlineGeneration
        val sessionId = inlineSessionId
        val suggestions = response.inlineSuggestions
        if (suggestions.isEmpty()) {
            inlineViews = emptyList()
            inlineViewsSessionId = -1L
            if (::keyboard.isInitialized) {
                keyboard.topStrip.clearInlineAutofill()
                refreshTopStrip()
            }
            return true
        }

        val dm = resources.displayMetrics
        val landscape = if (::keyboard.isInitialized) keyboard.landscape
        else resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE
        val chipHeightPx = IMELayoutSpec.inlineChipHeightPx(landscape, dm.density)
        val chipSize = Size(ViewGroup.LayoutParams.WRAP_CONTENT, chipHeightPx)
        val slots = arrayOfNulls<View>(suggestions.size)
        var remaining = suggestions.size

        fun publishProgress() {
            if (gen != inlineGeneration || sessionId != inlineSessionId) return
            val ordered = slots.filterNotNull()
            if (ordered.isNotEmpty() || remaining <= 0) {
                inlineViews = ordered
                inlineViewsSessionId = if (ordered.isNotEmpty()) sessionId else -1L
                if (::keyboard.isInitialized) {
                    if (ordered.isEmpty()) keyboard.topStrip.clearInlineAutofill()
                    refreshTopStrip()
                }
            }
        }

        suggestions.forEachIndexed { idx, suggestion ->
            val invoked = runCatching {
                suggestion.inflate(this, chipSize, mainExecutor) { view ->
                    if (gen != inlineGeneration || sessionId != inlineSessionId) return@inflate
                    slots[idx] = view
                    remaining--
                    publishProgress()
                }
            }.isSuccess
            if (!invoked) {
                remaining--
                publishProgress()
            }
        }
        return true
    }

    private fun clearInlineSuggestions(refresh: Boolean) {
        inlineGeneration++
        val hadViews = inlineViews.isNotEmpty()
        inlineViews = emptyList()
        inlineViewsSessionId = -1L
        if (::keyboard.isInitialized) {
            keyboard.topStrip.clearInlineAutofill()
            if (refresh && hadViews) refreshTopStrip()
        }
    }

    override fun onUpdateSelection(
        oldSelStart: Int,
        oldSelEnd: Int,
        newSelStart: Int,
        newSelEnd: Int,
        candidatesStart: Int,
        candidatesEnd: Int
    ) {
        super.onUpdateSelection(oldSelStart, oldSelEnd, newSelStart, newSelEnd, candidatesStart, candidatesEnd)
        val now = SystemClock.uptimeMillis()

        // Guard inline voice composing against self-edit selection callbacks (350ms window + span match)
        if (voiceComposingActive) {
            val isSelfVoiceGuard = VoiceInlinePolicy.isSelfComposingSelection(
                composingActive = true,
                newSelStart = newSelStart,
                newSelEnd = newSelEnd,
                candidatesStart = candidatesStart,
                candidatesEnd = candidatesEnd,
                lastComposingLength = lastVoiceComposingText.length,
                nowMs = now,
                selfGuardUntilMs = selfComposingUntilMs
            )
            if (!isSelfVoiceGuard) {
                val reason = if (newSelStart != newSelEnd) "存在选区冲突" else "光标已移动"
                detachVoiceInline(reason)
            }
            return
        }

        val composingStatus = ComposingSelectionPolicy.classify(
            composingActive = composingActive,
            newSelStart = newSelStart,
            newSelEnd = newSelEnd,
            candidatesStart = candidatesStart,
            candidatesEnd = candidatesEnd,
            lastComposingLength = lastComposingText.length,
            expectedCursorOffset = input.session.fullDisplayCursorOffset()
        )
        val isSelfComposingGuard = composingActive &&
            newSelStart == newSelEnd &&
            (now <= selfComposingUntilMs || composingStatus == ComposingSelectionStatus.IN_SPAN_AT_CURSOR)

        if (composingStatus == ComposingSelectionStatus.IN_SPAN_MOVED && now > selfComposingUntilMs) {
            // User tapped directly inside the pinyin composing span in the host editor:
            // update cursorOffset without clearing or abandoning the session.
            val displayOffset = newSelStart - candidatesStart
            val targetRaw = input.session.rawOffsetForFullDisplay(displayOffset)
            input.session.setCursor(targetRaw)
            input.recordHostComposingSelection(candidatesStart, newSelStart, lastComposingText.length)
            lastComposingCursor = input.session.fullDisplayCursorOffset()
        } else if (!isSelfComposingGuard) {
            if (composingActive) {
                // External tap / cursor reposition after self-edit window:
                // reset local tracking and composing session without deleting host text.
                resetComposingTracking()
                input.cancel(erase = false)
            }
            if (voiceRevertOffer != null && now > selfComposingUntilMs) {
                dismissVoiceRevertOffer(refresh = false)
            }
            if (now > selfComposingUntilMs) {
                cachedPolishHasContext = null
            }
            input.selection(newSelStart, newSelEnd, candidatesStart, candidatesEnd)
        } else if (composingActive && candidatesStart >= 0 && (candidatesEnd - candidatesStart) == lastComposingText.length) {
            input.recordHostComposingAnchor(candidatesStart)
        }
        if (::keyboard.isInitialized && !keyboard.isTrackpadActive) {
            if (candidateExpanded && !input.session.composing) {
                setCandidateExpanded(false)
            } else if (!voiceVisible && !drawerVisible) {
                keyboard.syncAutoCapitalizeOnSelectionMove()
                if (!input.session.composing) {
                    refreshContextAssociations()
                }
                refreshTopStrip()
            }
        }
    }

    override fun onFinishInput() {
        aiPredict.cancel()
        clearInlineSuggestions(refresh = false)
        observedDecorView?.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        observedDecorView = null
        if (::imeRoot.isInitialized) {
            imeRoot.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        }
        lastWindowInsets = null
        clearComposingText(erase = true)
        dismissVoiceRevertOffer(refresh = false)
        main.removeCallbacks(syncedClipExpiryRunnable)
        if (hasActiveVoiceFlow) {
            // Erase unfinished inline draft on the leaving editor before detaching.
            clearVoiceComposingSpan(erase = true)
            voiceInlineDetached = true
            if (voiceDetachReason.isEmpty()) voiceDetachReason = "已切换输入框"
            source = null
            input.finish()
        } else {
            input.finish()
            clearSession()
        }
        super.onFinishInput()
    }

    override fun onStartInputView(info: EditorInfo, restarting: Boolean) {
        super.onStartInputView(info, restarting)
        ensureKeyboardUpToDate()
        syncImeWindowSystemBars()
        candidateExpanded = false
        drawerVisible = false
        drawerSubPage = DrawerSubPage.GRID
        currentProfile = InputFieldProfile.classify(info.inputType)
        oneHandedMode = OneHandedMode.fromPref(prefs.getString("oneHandedMode", null))
        if (restarting || inlineViewsSessionId != inlineSessionId) {
            clearInlineSuggestions(refresh = false)
        observedDecorView?.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        observedDecorView = null
        if (::imeRoot.isInitialized) {
            imeRoot.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        }
        lastWindowInsets = null
        }
        keyboard.reset(info, currentProfile, oneHandedMode)
        keyboard.setSecureCollapsed(
            IMELayoutSpec.shouldCollapseTopStrip(input.session.secure, inlineViews.isNotEmpty())
        )
        val prevChoice = choice
        choice = prefs.getString("keyboardChoice", "").orEmpty()
        if (input.session.secure) {
            clearSensitiveClipCache()
            clearSyncedClipboardState()
        } else {
            inspectClipboardForPrompt()
            refreshSyncedClipboardOffer()
        }
        if (!currentProfile.secure) {
            IMEBasePackSyncer.triggerSyncIfMissing(this) {
                SharedPinyinEngine.notifyBasePacksUpdated()
            }
        }
        val proxyReady = HostComputeBridge.isProxyReady()
        lastProxyReady = proxyReady
        if (prevChoice != choice || !shouldSkipDiscoverOnStart()) {
            discover()
        }
        if (hasActiveVoiceFlow && !currentProfile.secure) {
            voiceVisible = true
            keyboard.setBodyMode(BodyMode.VOICE)
            lastVoicePanelSignature = ""
            renderVoicePanel()
            refreshTopStrip()
        } else {
            voiceVisible = false
            returnToTyping()
            refreshContextAssociations()
        }
    }

    override fun onFinishInputView(finishingInput: Boolean) {
        scan++
        aiPredict.cancel()
        clearInlineSuggestions(refresh = false)
        observedDecorView?.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        observedDecorView = null
        if (::imeRoot.isInitialized) {
            imeRoot.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        }
        lastWindowInsets = null
        clearComposingText(erase = true)
        dismissVoiceRevertOffer(refresh = false)
        main.removeCallbacks(syncedClipExpiryRunnable)
        if (finishingInput) {
            clearVoiceComposingSpan(erase = true)
            if (listening) {
                // Privacy: never keep microphone capturing when keyboard is dismissed.
                clearSession()
                voiceVisible = false
            } else if (hasActiveVoiceFlow) {
                voiceInlineDetached = true
                if (voiceDetachReason.isEmpty()) voiceDetachReason = "已切换输入框"
                source = null
            } else {
                clearSession()
                voiceVisible = false
            }
        }
        if (!hasActiveVoiceFlow) {
            input.cancel()
            voiceVisible = false
        }
        candidateExpanded = false
        drawerVisible = false
        if (::keyboard.isInitialized) keyboard.stopAllRepeats()
        super.onFinishInputView(finishingInput)
    }

    override fun onWindowHidden() {
        aiPredict.clearCache()
        flushUserLexiconAsync()
        super.onWindowHidden()
    }

    private fun flushUserLexiconAsync() {
        val store = userLexicon ?: return
        if (!lexiconWorker.isShutdown) {
            runCatching { lexiconWorker.execute { runCatching { store.flush() } } }
        }
    }

    override fun onDestroy() {
        scan++
        stopVoiceTimers()
        main.removeCallbacks(voiceRevertExpiryRunnable)
        voiceRevertOffer = null
        clearInlineSuggestions(refresh = false)
        observedDecorView?.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        observedDecorView = null
        if (::imeRoot.isInitialized) {
            imeRoot.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        }
        lastWindowInsets = null
        runCatching { clipboard?.removePrimaryClipChangedListener(clipListener) }
        runCatching { prefs.unregisterOnSharedPreferenceChangeListener(configPrefListener) }
        HostComputeBridge.removeListener(hostBridgeListener)
        SyncedClipboardStore.removeListener(syncedClipListener)
        clearSyncedClipboardState()
        clearSensitiveClipCache()
        clearSession()
        input.destroy()
        contextAssocTask?.cancel(true)
        contextAssocWorker.shutdownNow()
        flushUserLexiconAsync()
        lexiconWorker.shutdown()
        aiPredict.clearCache()
        aiPredictWorker.shutdownNow()
        probes.shutdownNow()
        super.onDestroy()
    }

    private fun stopVoiceTimers() {
        voicePopScheduled = false
        main.removeCallbacks(voicePopRunnable)
        main.removeCallbacks(voiceTimerRunnable)
    }

    private fun startVoiceTimer() {
        voiceStageStartedAtMs = SystemClock.uptimeMillis()
        main.removeCallbacks(voiceTimerRunnable)
        main.postDelayed(voiceTimerRunnable, 250L)
    }

    private fun scheduleVoicePopIfNeeded() {
        if (!voicePopScheduled && voiceQueue.hasPending && voiceVisible && (busy || listening)) {
            voicePopScheduled = true
            main.postDelayed(voicePopRunnable, voiceQueue.nextStepDelayMs())
        }
    }

    private fun clearSession() {
        generation++
        stopVoiceTimers()
        recording?.cancel()
        recording = null
        voiceCancelHandle?.cancel()
        voiceCancelHandle = null
        clearVoiceComposingSpan(erase = true)
        voiceQueue.reset()
        voiceInlineMode = false
        voiceInlineDetached = false
        voiceSharedMic = false
        voicePolishMode = false
        voiceDetachReason = ""
        voiceStageStartedAtMs = 0L
        lastVoicePanelSignature = ""
        voiceMirrorLabel = null
        voiceHeroLabel = null
        voiceSubLabel = null
        source = null
        activeRoute = null
        busy = false
        listening = false
        permissionNeeded = false
        result = ""
        before = ""
        replace = false
        selected = false
    }

    private fun effectiveConfigRevision(snap: IMEConfigSnapshot?): Int {
        val snapRev = snap?.revision ?: -1
        return if (snapRev >= 0) snapRev else HostComputeBridge.configRevision
    }

    private fun shouldSkipDiscoverOnStart(): Boolean {
        if (!HostComputeBridge.isProxyReady()) return false
        if (!hasSyncedConfigOnce) return false
        val currentRev = effectiveConfigRevision(readIMEConfigSnapshot(this))
        if (currentRev != lastDiscoveredConfigRevision) return false
        return online.isNotEmpty() || HostComputeBridge.connectedIP.isNotEmpty()
    }

    private fun discover() {
        val ticket = ++scan
        val snap = readIMEConfigSnapshot(this)
        routes = snap?.routes.orEmpty()
        lastDiscoveredConfigRevision = effectiveConfigRevision(snap)
        hasSyncedConfigOnce = true
        if (snap != null) {
            if (snap.activeHostID.isNotEmpty()) activeHostID = snap.activeHostID
            hostSelectionMode = snap.selectionMode
        } else if (HostComputeBridge.activeHostID.isNotEmpty()) {
            activeHostID = HostComputeBridge.activeHostID
        }
        if (routes.none { it.id == choice }) choice = ""
        // Keep warm online cache while refreshing asynchronously to avoid amnesia on keyboard reappear.
        val validIDs = routes.map { it.id }.toSet()
        online = rankComputeRoutes(online.filter { it.id in validIDs }, choice, activeHostID)
        val refreshed = mutableListOf<ComputeRoute>()
        pending = routes.size
        for (route in routes) {
            probes.execute {
                if (ticket != scan) return@execute
                val ok = runCatching { route.discover() }.isSuccess
                main.post {
                    if (ticket != scan) return@post
                    pending--
                    if (ok) {
                        refreshed.removeAll { it.id == route.id && it.ip == route.ip }
                        refreshed.add(route)
                        val bestForHost = refreshed
                            .filter { it.id == route.id }
                            .minWithOrNull(
                                compareBy<ComputeRoute>(
                                    { if (it.sameSubnet) 0 else 1 },
                                    { it.latency }
                                )
                            ) ?: route
                        online = rankComputeRoutes(
                            online.filterNot { it.id == route.id } + bestForHost,
                            choice,
                            activeHostID
                        )
                    } else if (pending == 0) {
                        val bestByHost = refreshed
                            .groupBy { it.id }
                            .values
                            .mapNotNull { group ->
                                group.minWithOrNull(
                                    compareBy<ComputeRoute>(
                                        { if (it.sameSubnet) 0 else 1 },
                                        { it.latency }
                                    )
                                )
                            }
                        online = rankComputeRoutes(bestByHost, choice, activeHostID)
                    }
                    if (::keyboard.isInitialized) {
                        if (drawerVisible) renderDrawer()
                        refreshTopStrip()
                    }
                }
            }
        }
    }

    private fun target(): ComputeRoute? {
        val ranked = rankComputeRoutes(online, choice, activeHostID)
        if (choice.isNotEmpty()) {
            ranked.firstOrNull { it.id == choice }?.let { return it }
        }
        return ranked.firstOrNull()
    }

    private fun hostShortTitle(): String {
        val route = activeRoute ?: target()
        val name = routes.firstOrNull { it.id == choice }?.name
        return when {
            route != null -> route.name + " ▾"
            HostComputeBridge.isProxyReady() -> HostComputeBridge.hostName.ifBlank { "电脑" } + " ▾"
            routes.isEmpty() -> "配对电脑 ▾"
            pending > 0 -> "探测中…"
            else -> (name ?: "电脑") + "离线 ▾"
        }
    }

    private fun drawerHostPillTitle(): String {
        val route = activeRoute ?: target()
        val name = routes.firstOrNull { it.id == choice }?.name
        return when {
            route != null -> "${route.name} · 在线"
            HostComputeBridge.isProxyReady() -> "${HostComputeBridge.hostName.ifBlank { "电脑" }} · 在线"
            routes.isEmpty() -> "未配对电脑"
            pending > 0 -> "探测电脑中…"
            else -> "${name ?: "电脑"} · 离线"
        }
    }

    private fun hostStatusColor(): Int = with(keyboard) {
        when {
            activeRoute != null || target() != null || HostComputeBridge.isProxyReady() -> statusOnline
            routes.isNotEmpty() && pending > 0 -> statusScanning
            else -> statusOffline
        }
    }

    // ---- Clipboard quick-paste (zero repeated Android 12+ Toasts, Android 13+ sensitive masking) ----

    private fun clearSensitiveClipCache() {
        cachedClipText = null
        cachedClipExtractedUrl = null
        cachedClipSensitive = false
        clipPromptLabel = null
        clipPromptExtractedUrl = null
        clipPromptKey = 0L
    }

    private fun clipDescriptionTimestamp(desc: ClipDescription): Long {
        val ts = if (Build.VERSION.SDK_INT >= 26) desc.timestamp else 0L
        return if (ts > 0L) ts else syntheticClipSeq
    }

    private fun isSensitiveClip(desc: ClipDescription): Boolean {
        return desc.extras?.getBoolean(EXTRA_IS_SENSITIVE, false) == true
    }

    private fun inspectClipboardForPrompt() {
        if (input.session.secure) {
            clearSensitiveClipCache()
            return
        }
        val cm = clipboard ?: return
        val desc = runCatching { cm.primaryClipDescription }.getOrNull() ?: run {
            clipPromptLabel = null
            clipPromptExtractedUrl = null
            return
        }
        val hasTextMime = (0 until desc.mimeTypeCount).any { idx ->
            val mime = desc.getMimeType(idx)
            mime.startsWith("text/") || mime == ClipDescription.MIMETYPE_TEXT_PLAIN || mime == ClipDescription.MIMETYPE_TEXT_HTML
        }
        if (!hasTextMime) {
            clipPromptLabel = null
            clipPromptExtractedUrl = null
            return
        }
        val key = clipDescriptionTimestamp(desc)
        if (key == 0L || key == lastHandledClipKey) {
            clipPromptLabel = null
            clipPromptExtractedUrl = null
            return
        }
        val now = System.currentTimeMillis()
        // Enforce 5-minute TTL using description timestamp when available
        val realTimestamp = if (Build.VERSION.SDK_INT >= 26) desc.timestamp else 0L
        if (realTimestamp > 0L && now - realTimestamp > CLIP_TTL_MS) {
            clipPromptLabel = null
            clipPromptExtractedUrl = null
            return
        }

        // Android 13+ sensitive content (passwords / OTP): NEVER read or show plaintext before user taps!
        if (isSensitiveClip(desc)) {
            cachedClipKey = key
            cachedClipTimeMs = if (realTimestamp > 0L) realTimestamp else now
            cachedClipText = null
            cachedClipExtractedUrl = null
            cachedClipSensitive = true
            clipPromptKey = key
            clipPromptLabel = "🔒 粘贴敏感内容"
            clipPromptExtractedUrl = null
            return
        }

        // Reuse in-memory cache for the same timestamp so switching fields never re-reads primaryClip (zero extra Toast!)
        if (cachedClipKey == key && !cachedClipSensitive && !cachedClipText.isNullOrEmpty()) {
            if (now - cachedClipTimeMs <= CLIP_TTL_MS) {
                clipPromptKey = key
                clipPromptLabel = formatClipSummary(cachedClipText!!)
                clipPromptExtractedUrl = cachedClipExtractedUrl
                return
            } else {
                clipPromptLabel = null
                clipPromptExtractedUrl = null
                return
            }
        }

        // Read primaryClip ONCE for this new timestamp
        val text = runCatching {
            val clip = cm.primaryClip ?: return@runCatching null
            if (clip.itemCount <= 0) return@runCatching null
            clip.getItemAt(0)?.coerceToText(this)?.toString()?.take(CLIP_MAX_CHARS)
        }.getOrNull()

        if (text.isNullOrBlank()) {
            lastHandledClipKey = key
            clipPromptLabel = null
            clipPromptExtractedUrl = null
            return
        }
        val extracted = ClipboardLinkExtractor.extract(text)
        val mixedLinkUrl = if (extracted != null && !extracted.isPureUrl) extracted.url else null

        cachedClipKey = key
        cachedClipTimeMs = if (realTimestamp > 0L) realTimestamp else now
        cachedClipText = text
        cachedClipExtractedUrl = mixedLinkUrl
        cachedClipSensitive = false
        clipPromptKey = key
        clipPromptLabel = formatClipSummary(text)
        clipPromptExtractedUrl = mixedLinkUrl
    }

    private fun formatClipSummary(raw: String): String =
        InputFieldProfile.formatClipboardPrompt(raw, currentProfile.numericField)

    internal fun pasteQuickClipboard() {
        val key = clipPromptKey
        if (input.session.secure) {
            clearSensitiveClipCache()
            refreshTopStrip()
            return
        }
        val textToPaste = if (cachedClipSensitive) {
            // Read sensitive clipboard ONLY on explicit user tap, then wipe immediately
            val fresh = runCatching {
                val clip = clipboard?.primaryClip ?: return@runCatching null
                if (clip.itemCount <= 0) return@runCatching null
                clip.getItemAt(0)?.coerceToText(this)?.toString()?.take(CLIP_MAX_CHARS)
            }.getOrNull()
            clearSensitiveClipCache()
            fresh
        } else {
            val cached = cachedClipText
            cachedClipText = null
            cachedClipExtractedUrl = null
            cached
        }
        if (key != 0L) lastHandledClipKey = key
        clipPromptLabel = null
        clipPromptExtractedUrl = null
        clipPromptKey = 0L
        if (!textToPaste.isNullOrEmpty()) {
            input.settle {
                currentInputConnection?.commitText(textToPaste, 1)
                resetComposingTracking()
                refreshTopStrip()
            }
        } else {
            refreshTopStrip()
        }
    }

    internal fun pasteQuickClipboardLink() {
        val key = clipPromptKey
        if (input.session.secure || cachedClipSensitive) {
            clearSensitiveClipCache()
            refreshTopStrip()
            return
        }
        val urlToPaste = clipPromptExtractedUrl ?: cachedClipExtractedUrl
        cachedClipText = null
        cachedClipExtractedUrl = null
        if (key != 0L) lastHandledClipKey = key
        clipPromptLabel = null
        clipPromptExtractedUrl = null
        clipPromptKey = 0L
        if (!urlToPaste.isNullOrEmpty()) {
            input.settle {
                currentInputConnection?.commitText(urlToPaste, 1)
                resetComposingTracking()
                refreshTopStrip()
            }
        } else {
            refreshTopStrip()
        }
    }

    internal fun dismissQuickClipboard() {
        if (clipPromptKey != 0L) lastHandledClipKey = clipPromptKey
        clearSensitiveClipCache()
        refreshTopStrip()
    }

    // ---- Cross-device synced clipboard offer (noBackupFilesDir/synced_clipboard.json) ----

    private fun clearSyncedClipboardState() {
        main.removeCallbacks(syncedClipExpiryRunnable)
        syncedClipOffer = null
    }

    private fun refreshSyncedClipboardOffer() {
        main.removeCallbacks(syncedClipExpiryRunnable)
        if (input.session.secure) {
            syncedClipOffer = null
            return
        }
        val now = System.currentTimeMillis()
        val offer = runCatching { syncedClipboardStore.activeOffer(now) }.getOrNull()
        syncedClipOffer = offer
        if (offer != null) {
            val delayMs = offer.remainingMs(now).coerceAtLeast(50L)
            main.postDelayed(syncedClipExpiryRunnable, delayMs)
        }
    }

    private fun activeSyncedClipOffer(): SyncedClipboardStore.Item? {
        if (input.session.secure) {
            clearSyncedClipboardState()
            return null
        }
        val offer = syncedClipOffer ?: return null
        if (offer.isExpired()) {
            clearSyncedClipboardState()
            return null
        }
        return offer
    }

    internal fun pasteSyncedClipboard() {
        val offer = activeSyncedClipOffer() ?: run {
            refreshTopStrip()
            return
        }
        clearSyncedClipboardState()
        syncedClipboardStore.markConsumed(offer.sha256)
        if (cachedClipText == offer.text) {
            if (clipPromptKey != 0L) lastHandledClipKey = clipPromptKey
            clearSensitiveClipCache()
        }
        input.settle {
            currentInputConnection?.commitText(offer.text, 1)
            resetComposingTracking()
            refreshTopStrip()
        }
    }

    internal fun dismissSyncedClipboard() {
        val offer = syncedClipOffer
        clearSyncedClipboardState()
        if (offer != null) {
            syncedClipboardStore.markConsumed(offer.sha256)
            if (cachedClipText == offer.text) {
                if (clipPromptKey != 0L) lastHandledClipKey = clipPromptKey
                clearSensitiveClipCache()
            }
        }
        refreshTopStrip()
    }

    private fun pasteFromDrawer() {
        if (input.session.secure) return
        val text = runCatching {
            val clip = clipboard?.primaryClip ?: return@runCatching null
            if (clip.itemCount <= 0) return@runCatching null
            clip.getItemAt(0)?.coerceToText(this)?.toString()?.take(CLIP_MAX_CHARS)
        }.getOrNull()
        returnToTyping()
        input.settle {
            val ic = currentInputConnection
            if (!text.isNullOrEmpty() && ic != null) {
                ic.commitText(text, 1)
                resetComposingTracking()
            } else {
                ic?.performContextMenuAction(android.R.id.paste)
            }
        }
    }

    // ---- Spacebar Trackpad cursor movement with focus-escape protection ----

    internal fun onTrackpadStateChanged(active: Boolean) {
        input.setTrackpadActive(active)
        if (active) {
            clearContextAssociations(clearDismissed = false)
            dismissQuickClipboard()
            dismissVoiceRevertOffer(refresh = false)
            if (input.session.composing) {
                refreshTopStrip()
            } else {
                keyboard.topStrip.showTrackpad()
            }
        } else {
            if (!input.session.composing) {
                refreshContextAssociations()
            }
            refreshTopStrip()
        }
    }

    internal fun moveComposingCursor(dir: Int): Boolean {
        val session = input.session
        if (!session.composing) return false
        if (!session.moveCursor(dir)) return false
        input.syncComposingCursor()
        lastComposingCursor = session.fullDisplayCursorOffset()
        refreshTopStrip()
        return true
    }

    internal fun onPreeditCursorTap(displayOffset: Int) {
        val session = input.session
        if (!session.composing) return
        val targetRaw = session.rawOffsetForFullDisplay(displayOffset)
        if (session.setCursor(targetRaw)) {
            if (::keyboard.isInitialized) {
                keyboard.performKeyHaptic(IMEKeyboard.HapticKind.CHAR, keyboard)
            }
            input.syncComposingCursor()
            lastComposingCursor = session.fullDisplayCursorOffset()
            refreshTopStrip()
        } else if (::keyboard.isInitialized) {
            keyboard.topStrip.candidateBar.setPreeditCursorOffset(session.fullDisplayCursorOffset())
        }
    }

    internal fun moveCursorByDpad(dir: Int): Boolean {
        if (input.session.composing) {
            return moveComposingCursor(dir)
        }
        val ic = currentInputConnection ?: return false
        if (dir < 0) {
            val beforeText = ic.getTextBeforeCursor(1, 0)
            if (beforeText.isNullOrEmpty()) {
                val extracted = runCatching { ic.getExtractedText(ExtractedTextRequest(), 0) }.getOrNull()
                if (extracted == null || extracted.selectionStart <= 0) {
                    return false // At text start: prevent DPAD_LEFT from escaping focus to host UI buttons!
                }
            }
            sendDownUpKeyEvents(KeyEvent.KEYCODE_DPAD_LEFT)
            return true
        } else if (dir > 0) {
            val afterText = ic.getTextAfterCursor(1, 0)
            if (afterText.isNullOrEmpty()) {
                val extracted = runCatching { ic.getExtractedText(ExtractedTextRequest(), 0) }.getOrNull()
                if (extracted == null || extracted.text == null || extracted.selectionEnd >= extracted.text.length) {
                    return false // At text end: prevent DPAD_RIGHT from escaping focus!
                }
            }
            sendDownUpKeyEvents(KeyEvent.KEYCODE_DPAD_RIGHT)
            return true
        }
        return false
    }

    // ---- TopStrip / CandidateGrid / Drawer / Voice coordination ----

    internal fun dismissVoiceRevertOffer(refresh: Boolean = true) {
        main.removeCallbacks(voiceRevertExpiryRunnable)
        lastRevertPolishStyle = PolishStyle.NATURAL
        if (voiceRevertOffer != null) {
            voiceRevertOffer = null
            if (refresh) refreshTopStrip()
        }
    }

    private fun createTextPolishRevertOffer(
        finalText: String,
        rawText: String,
        aiModel: String,
        nowMs: Long,
        connectionToken: Int
    ): VoiceRevertOffer? {
        if (finalText.isEmpty() || rawText.isEmpty()) return null
        return VoiceRevertPolicy.create(
            finalText = finalText,
            rawText = rawText,
            aiModel = aiModel,
            polished = true,
            nowMs = nowMs,
            connectionToken = connectionToken
        ) ?: VoiceRevertOffer(
            finalText = finalText,
            rawText = rawText,
            aiModel = aiModel,
            expiresAtMs = nowMs + VoiceRevertPolicy.TTL_MS,
            connectionToken = connectionToken
        )
    }

    internal fun revertPolishedToRaw() {
        val offer = voiceRevertOffer ?: return
        dismissVoiceRevertOffer(refresh = false)
        if (offer.finalText == offer.rawText) {
            refreshTopStrip()
            return
        }
        val ic = currentInputConnection
        val now = SystemClock.uptimeMillis()
        val sel = ic?.let { runCatching { it.getSelectedText(0)?.toString() }.getOrNull() }
        val beforeText = ic?.let { runCatching { it.getTextBeforeCursor(offer.finalText.length, 0)?.toString() }.getOrNull() }
        if (ic != null && VoiceRevertPolicy.canRevert(
                offer = offer,
                nowMs = now,
                currentConnectionToken = System.identityHashCode(ic),
                selectedText = sel,
                textBeforeCursor = beforeText
            )
        ) {
            selfComposingUntilMs = now + SELF_COMPOSING_GUARD_MS
            ic.beginBatchEdit()
            try {
                if (ic.deleteSurroundingText(offer.finalText.length, 0)) {
                    if (!ic.commitText(offer.rawText, 1)) {
                        ic.commitText(offer.finalText, 1)
                    }
                }
            } finally {
                ic.endBatchEdit()
            }
            resetComposingTracking()
        }
        refreshTopStrip()
    }

    internal fun onUserTypingKey() {
        dismissVoiceRevertOffer(refresh = false)
        cachedPolishHasContext = true
        if (!input.session.composing) {
            if (input.session.chinese && !input.session.secure) {
                preComposeContextTail = lastContextAssocTail.ifEmpty {
                    PinyinDecoder.extractHanTail(
                        runCatching { currentInputConnection?.getTextBeforeCursor(16, 0) }.getOrNull(),
                        maxChars = 4
                    )
                }
            } else {
                preComposeContextTail = ""
            }
        }
        clearContextAssociations(clearDismissed = true)
        if (clipPromptLabel != null) {
            dismissQuickClipboard()
        }
    }

    internal fun onCandidatePicked(item: Candidate) {
        aiPredict.cancel()
        dismissVoiceRevertOffer(refresh = false)
        val wasExpanded = candidateExpanded
        val prevContext = input.session.previous.ifEmpty { lastContextAssocTail }
        val inSession = input.session.composing || input.session.allChoices.any { it == item }
        if (inSession) {
            clearContextAssociations(clearDismissed = true)
            input.choose(item)
        } else if (contextAssociations.any { it == item }) {
            // Cursor-context association pick: insert directly at cursor and chain next association!
            val ic = currentInputConnection
            if (ic != null) {
                selfComposingUntilMs = SystemClock.uptimeMillis() + SELF_COMPOSING_GUARD_MS
                ic.commitText(item.text, 1)
                resetComposingTracking()
                val isSecure = input.session.secure
                if (!isSecure) {
                    val prevCtx = prevContext.ifEmpty { null }
                    lexiconWorker.execute {
                        ensureUserLexiconOnBackground().recordCommit(
                            text = item.text,
                            pinyin = null,
                            prevContext = prevCtx,
                            secure = false
                        )
                    }
                }
                onWordCommittedHook?.invoke(item.text, prevContext)
                dismissedContextAssocTail = ""
                val chainedTail = PinyinDecoder.extractHanTail(lastContextAssocTail + item.text, 4).ifEmpty { item.text }
                refreshContextAssociations(explicitTail = chainedTail)
            }
        }
        if (wasExpanded) {
            setCandidateExpanded(false)
        }
    }

    internal fun onDismissSuggestionsOrDrawer() {
        val currentTail = PinyinDecoder.extractHanTail(currentInputConnection?.getTextBeforeCursor(16, 0), 4)
        dismissedContextAssocTail = currentTail
        clearContextAssociations(clearDismissed = false)
        input.dismissSuggestions()
        refreshTopStrip()
    }

    private fun clearContextAssociations(clearDismissed: Boolean) {
        contextAssocTask?.cancel(true)
        contextAssocTask = null
        contextAssocGen++
        contextAssociations = emptyList()
        lastContextAssocTail = ""
        if (clearDismissed) dismissedContextAssocTail = ""
    }

    private fun refreshContextAssociations(explicitTail: String? = null) {
        if (!::keyboard.isInitialized) return
        val session = input.session
        if (!session.chinese || session.secure || session.composing || session.voice ||
            voiceVisible || drawerVisible || keyboard.isTrackpadActive || !keyboard.isLettersPage
        ) {
            if (contextAssociations.isNotEmpty() || contextAssocTask != null) {
                clearContextAssociations(clearDismissed = false)
            }
            return
        }
        val ic = currentInputConnection ?: return
        if (explicitTail == null) {
            val sel = runCatching { ic.getSelectedText(0) }.getOrNull()
            if (!sel.isNullOrEmpty()) {
                clearContextAssociations(clearDismissed = true)
                return
            }
        }
        val tail = explicitTail ?: PinyinDecoder.extractHanTail(
            runCatching { ic.getTextBeforeCursor(16, 0) }.getOrNull(),
            maxChars = 4
        )
        if (tail.isEmpty()) {
            if (contextAssociations.isNotEmpty() || lastContextAssocTail.isNotEmpty()) {
                clearContextAssociations(clearDismissed = true)
                refreshTopStrip()
            }
            return
        }
        if (tail == dismissedContextAssocTail) return
        dismissedContextAssocTail = ""
        if (tail == lastContextAssocTail && (contextAssociations.isNotEmpty() || contextAssocTask != null)) {
            return
        }
        lastContextAssocTail = tail
        val ticket = ++contextAssocGen
        val extra = extraAssociationsFor(tail, 16)
        contextAssocTask?.cancel(true)
        contextAssocTask = contextAssocWorker.submit {
            val hits = runCatching {
                contextAssocDecoder.nextForContext(tail, ticket, extra = extra, limit = 16)
            }.getOrDefault(emptyList())
            main.post {
                if (ticket != contextAssocGen || input.session.composing || !input.session.chinese ||
                    input.session.secure || voiceVisible || drawerVisible
                ) return@post
                contextAssocTask = null
                contextAssociations = hits
                refreshTopStrip()
            }
        }
    }

    internal fun setCandidateExpanded(expanded: Boolean) {
        if (expanded && !input.session.composing && input.session.allChoices.isEmpty()) return
        candidateExpanded = expanded
        if (expanded) {
            drawerVisible = false
            voiceVisible = false
            keyboard.setBodyMode(BodyMode.CANDIDATE_GRID)
            input.requestExpandedChoices()
        } else if (!drawerVisible && !voiceVisible) {
            keyboard.setBodyMode(BodyMode.TYPING)
        }
        syncCandidateAndTopStrip()
    }

    internal fun toggleDrawer() {
        if (drawerVisible) {
            returnToTyping()
        } else {
            openDrawer(DrawerSubPage.GRID)
        }
    }

    internal fun toggleDrawerHostPicker() {
        if (!drawerVisible) {
            openDrawer(DrawerSubPage.HOSTS)
            return
        }
        drawerSubPage = if (drawerSubPage == DrawerSubPage.HOSTS) DrawerSubPage.GRID else DrawerSubPage.HOSTS
        if (drawerSubPage == DrawerSubPage.HOSTS) {
            discover()
        }
        renderDrawer()
        refreshTopStrip()
    }

    private fun openDrawer(subPage: DrawerSubPage = DrawerSubPage.GRID) {
        dismissVoiceRevertOffer(refresh = false)
        candidateExpanded = false
        voiceVisible = false
        drawerVisible = true
        drawerSubPage = subPage
        if (subPage == DrawerSubPage.HOSTS) {
            discover()
        }
        keyboard.setBodyMode(BodyMode.DRAWER)
        renderDrawer()
        refreshTopStrip()
    }

    internal fun setOneHandedMode(mode: OneHandedMode) {
        oneHandedMode = mode
        prefs.edit().putString("oneHandedMode", mode.prefValue).apply()
        if (::keyboard.isInitialized) {
            keyboard.setOneHandedMode(mode)
            if (drawerVisible) {
                returnToTyping()
            }
        }
    }

    internal fun showSystemImePicker() {
        clearComposingText(erase = true)
        input.cancel()
        val imm = getSystemService(InputMethodManager::class.java)
        if (imm != null) {
            imm.showInputMethodPicker()
        } else if (Build.VERSION.SDK_INT >= 28) {
            switchToNextInputMethod(false)
        }
    }

    internal fun cancelVoiceAndReturn() {
        returnToTyping()
    }

    internal fun returnToTyping() {
        if (input.session.voice) input.cancel()
        clearSession()
        autoApplyRepolish = false
        polishRawSource = ""
        candidateExpanded = false
        drawerVisible = false
        drawerSubPage = DrawerSubPage.GRID
        voiceVisible = false
        keyboard.setSecureCollapsed(
            IMELayoutSpec.shouldCollapseTopStrip(input.session.secure, inlineViews.isNotEmpty())
        )
        keyboard.refreshSurfaceInPlace()
        keyboard.setBodyMode(BodyMode.TYPING)
        refreshTopStrip()
    }

    internal fun triggerVoice() {
        voiceTapElapsedMs = android.os.SystemClock.elapsedRealtime()
        voiceLiveLogged = false
        dismissVoiceRevertOffer(refresh = false)
        submit(polish = false)
    }

    internal fun triggerPolish(style: String = PolishStyle.NATURAL) {
        dismissVoiceRevertOffer(refresh = false)
        submit(polish = true, polishStyle = PolishStyle.normalize(style))
    }

    internal fun repolishFromRevert(style: String) {
        if (busy) return
        val offer = voiceRevertOffer ?: return
        val normalized = PolishStyle.normalize(style)
        if (normalized == lastRevertPolishStyle) return
        val ic = currentInputConnection ?: run {
            dismissVoiceRevertOffer(refresh = true)
            return
        }
        val now = SystemClock.uptimeMillis()
        val sel = runCatching { ic.getSelectedText(0)?.toString() }.getOrNull()
        val beforeText = runCatching { ic.getTextBeforeCursor(offer.finalText.length, 0)?.toString() }.getOrNull()
        if (!VoiceRevertPolicy.canRevert(
                offer = offer,
                nowMs = now,
                currentConnectionToken = System.identityHashCode(ic),
                selectedText = sel,
                textBeforeCursor = beforeText
            )
        ) {
            dismissVoiceRevertOffer(refresh = false)
            voice("光标或文字已改变，无法直接切换润色方向")
            return
        }
        dismissVoiceRevertOffer(refresh = false)
        submit(
            polish = true,
            polishStyle = normalized,
            overrideRawText = offer.rawText,
            overrideReplaceTarget = offer.finalText,
            overrideConnection = ic
        )
    }

    private fun canShowInlinePolish(): Boolean {
        if (input.session.secure || busy) return false
        if (activeRoute == null && target() == null) return false
        cachedPolishHasContext?.let { return it }
        val ic = currentInputConnection ?: return false
        val sel = runCatching { ic.getSelectedText(0) }.getOrNull()
        val ok = if (!sel.isNullOrBlank()) true else {
            val prev = runCatching { ic.getTextBeforeCursor(64, 0) }.getOrNull()
            !prev.isNullOrBlank()
        }
        cachedPolishHasContext = ok
        return ok
    }

    private fun resetComposingTracking() {
        composingActive = false
        lastComposingText = ""
        lastComposingCursor = -1
        composingConnection = null
        selfComposingUntilMs = 0L
    }

    private fun syncComposingText() {
        val session = input.session
        val ic = currentInputConnection
        if (session.composing && !session.secure && !voiceVisible && !voiceComposingActive && !input.isBarOnly && ic != null) {
            val preedit = session.preview
            if (preedit.isEmpty()) {
                clearComposingText(erase = true)
                return
            }
            val displayCursor = session.fullDisplayCursorOffset().coerceIn(0, preedit.length)
            if (!composingActive || lastComposingText != preedit || lastComposingCursor != displayCursor || composingConnection !== ic) {
                selfComposingUntilMs = SystemClock.uptimeMillis() + SELF_COMPOSING_GUARD_MS
                // Skip duplicate Binder IPC when PinyinInput.preview() already pushed this exact span & cursor.
                val alreadySynced = input.activeSpan == preedit &&
                    input.activeConnection === ic &&
                    (input.activeCursorOffset == displayCursor || input.activeAnchor < 0)
                val applied = if (alreadySynced) {
                    true
                } else {
                    runCatching {
                        input.syncComposingCursor()
                        input.activeSpan == preedit
                    }.getOrDefault(false)
                }
                if (applied) {
                    composingActive = true
                    lastComposingText = preedit
                    lastComposingCursor = displayCursor
                    composingConnection = ic
                } else {
                    resetComposingTracking()
                }
            }
        } else if (composingActive) {
            // Composing ended via commitText (atomic span replacement) or PinyinInput clearSpan/cancel:
            // synchronize local tracking state cleanly.
            composingActive = false
            lastComposingText = ""
            lastComposingCursor = -1
            composingConnection = null
        }
    }

    private fun clearComposingText(erase: Boolean) {
        if (!composingActive) {
            lastComposingText = ""
            lastComposingCursor = -1
            composingConnection = null
            return
        }
        val targetConnection = composingConnection
        composingActive = false
        lastComposingText = ""
        lastComposingCursor = -1
        composingConnection = null
        if (!erase) return
        val ic = currentInputConnection
        if (ic != null && ic === targetConnection) {
            selfComposingUntilMs = SystemClock.uptimeMillis() + SELF_COMPOSING_GUARD_MS
            runCatching {
                ic.setComposingText("", 1)
                ic.finishComposingText()
            }
        }
    }

    private fun syncCandidateAndTopStrip() {
        syncComposingText()
        val session = input.session
        // Clear stale inline autofill views immediately once Chinese pinyin composing begins
        if (session.composing && inlineViews.isNotEmpty()) {
            clearInlineSuggestions(refresh = false)
        observedDecorView?.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        observedDecorView = null
        if (::imeRoot.isInitialized) {
            imeRoot.removeOnLayoutChangeListener(imeInsetsLayoutListener)
        }
        lastWindowInsets = null
        }
        keyboard.syncComposingState()
        if (candidateExpanded) {
            val items = session.allChoices
            if (!session.composing && items.isEmpty()) {
                candidateExpanded = false
                if (!drawerVisible && !voiceVisible) {
                    keyboard.setBodyMode(BodyMode.TYPING)
                }
            } else {
                keyboard.candidateGrid.render(
                    items = items,
                    composing = session.composing,
                    scrollKey = "${session.generation}:${session.composing}"
                )
            }
        }
        refreshTopStrip()
        scheduleOrCancelAIPredict()
    }

    private fun isAIPredictBackendAvailable(): Boolean =
        (activeRoute ?: target())?.aiPredictSupported == true || HostComputeBridge.isProxyReady()

    private fun scheduleOrCancelAIPredict() {
        if (!::keyboard.isInitialized) return
        val session = input.session
        if (session.secure) {
            aiPredict.clearCache()
            return
        }
        if (session.stale) {
            aiPredict.cancel()
            return
        }
        val aiEnabled = imePrefs.getBoolean("aiCandidateEnabled", true)
        val contextBefore = if (aiEnabled && session.composing && session.raw.length >= AIPredictPolicy.MIN_CLEAN_RAW_LEN) {
            runCatching { currentInputConnection?.getTextBeforeCursor(40, 0)?.toString().orEmpty() }.getOrDefault("")
        } else {
            ""
        }
        aiPredict.onStateChanged(
            enabled = aiEnabled,
            effectiveChinese = session.chinese,
            composing = session.composing,
            secure = session.secure,
            voice = session.voice || voiceVisible,
            drawerOpen = drawerVisible,
            candidateExpanded = candidateExpanded,
            trackpadActive = keyboard.isTrackpadActive,
            isCursorAtEnd = session.isCursorAtEnd,
            generation = session.generation,
            rawPinyin = session.raw,
            selectedPrefix = session.selectedText,
            topLocal = session.allChoices.filterNot { it.isAI }.take(3).map { it.text },
            contextBefore = contextBefore,
            backendAvailable = isAIPredictBackendAvailable(),
            onSuggestionReady = { gen, raw, aiText ->
                if (
                    !::keyboard.isInitialized ||
                    voiceVisible ||
                    drawerVisible ||
                    candidateExpanded ||
                    keyboard.isTrackpadActive ||
                    !keyboard.topStrip.candidateBar.canAcceptAIInjection()
                ) {
                    return@onStateChanged
                }
                if (input.session.injectAICandidate(gen, raw, aiText)) {
                    refreshTopStrip()
                }
            }
        )
    }

    internal fun refreshTopStrip() {
        if (!::keyboard.isInitialized) return
        val session = input.session
        val hasInline = inlineViews.isNotEmpty()
        val collapsed = IMELayoutSpec.shouldCollapseTopStrip(session.secure, hasInline)
        keyboard.setSecureCollapsed(collapsed)
        if (collapsed) {
            keyboard.topStrip.clearInlineAutofill()
            return
        }

        // Priority 0b: Password field with active system/Bitwarden Inline Autofill -> show ONLY secure autofill chips
        if (session.secure) {
            keyboard.topStrip.showInlineAutofill(inlineViews, secure = true, statusDotColor = hostStatusColor())
            return
        }

        // Priority 1: Trackpad (keep CandidateBar preedit visible with live cursor when composing)
        if (keyboard.isTrackpadActive && !session.composing) {
            keyboard.topStrip.showTrackpad()
            return
        }

        // Priority 2: Voice dictation / AI polish (Unified Desktop Capsule strip)
        if (voiceVisible) {
            val phase = voiceQueue.phase
            val dotColor = when (phase) {
                VoicePhase.LISTENING -> keyboard.danger
                VoicePhase.CONNECTING -> keyboard.statusScanning
                VoicePhase.TRANSCRIBING -> keyboard.accentText
                VoicePhase.POLISHING -> keyboard.indigo
                VoicePhase.RECOVERY, VoicePhase.COMPLETED -> keyboard.statusOnline
                else -> keyboard.statusOffline
            }
            val canSkip = voiceQueue.canSkipPolish && busy
            val screenWidthDp = resources.configuration.screenWidthDp
            val modelMaxCols = when {
                canSkip && screenWidthDp in 1..389 -> 15
                canSkip -> 20
                screenWidthDp in 1..389 -> 20
                else -> 28
            }
            val routeName = (activeRoute ?: target())?.name.orEmpty()
            val statusLabel = when (phase) {
                VoicePhase.POLISHING -> VoiceModelBadge.formatPolishingBadge(voiceQueue.aiModel, modelMaxCols)
                VoicePhase.LISTENING -> when {
                    voiceSharedMic && routeName.isNotEmpty() -> "共享麦 · $routeName"
                    routeName.isNotEmpty() -> "录音中 · $routeName"
                    else -> "录音中"
                }
                VoicePhase.TRANSCRIBING -> if (routeName.isNotEmpty()) "识别中 · $routeName" else "识别中…"
                VoicePhase.CONNECTING -> "连接中…"
                VoicePhase.RECOVERY -> when {
                    voicePolishMode -> "润色预览"
                    voiceDetachReason.isNotEmpty() -> "$voiceDetachReason · 待插入"
                    else -> "转写完成 · 待插入"
                }
                else -> voiceStatusText.ifEmpty { "语音输入" }
            }
            val showTimer = (listening || busy) && voiceStageStartedAtMs > 0L &&
                (phase == VoicePhase.LISTENING || phase == VoicePhase.TRANSCRIBING || phase == VoicePhase.POLISHING)
            val elapsedText = if (showTimer) {
                VoiceModelBadge.formatElapsed(SystemClock.uptimeMillis() - voiceStageStartedAtMs)
            } else {
                ""
            }
            keyboard.topStrip.showVoice(
                phase = phase,
                statusText = statusLabel,
                dotColor = dotColor,
                elapsedText = elapsedText,
                canSkipPolish = canSkip,
                hostTitle = hostShortTitle(),
                onStop = { stop() },
                onSkipPolish = { skipPolish() },
                onHost = { openDrawer(DrawerSubPage.HOSTS) }
            )
            return
        }

        // Priority 2b: Drawer top bar ([⌃] + [💻 <主机名> · 在线 ●] + [⚙])
        if (drawerVisible) {
            keyboard.topStrip.showDrawer(
                hostLabel = drawerHostPillTitle(),
                statusDotColor = hostStatusColor(),
                hostPickerActive = drawerSubPage == DrawerSubPage.HOSTS
            )
            return
        }

        // Priority 3a: Expanded candidate panel
        if (candidateExpanded) {
            val header = if (session.composing) session.preview else "联想候选"
            keyboard.topStrip.showExpandedHeader(header)
            return
        }

        // Priority 3b: Chinese composing candidates
        if (!drawerVisible && keyboard.isLettersPage && session.chinese && session.composing) {
            val displayedChoices = session.allChoices
            val showPreeditRow = input.isBarOnly && !composingActive
            keyboard.topStrip.candidateBar.setPreeditCursorOffset(session.fullDisplayCursorOffset())
            keyboard.topStrip.showCandidates(
                items = displayedChoices,
                composing = true,
                previewText = session.preview,
                barOnly = showPreeditRow,
                showLeftDrawerBtn = false,
                scrollResetKey = "zh:${session.generation}",
                isEnglishMode = false,
                allowExpand = true,
                isStale = session.stale
            )
            return
        }

        // Priority 3c: Android 11+ Inline Autofill strip (Bitwarden / Google / system / SMS OTP)
        if (!drawerVisible && hasInline) {
            keyboard.topStrip.showInlineAutofill(inlineViews, secure = false, statusDotColor = hostStatusColor())
            return
        }

        // Priority 3d: 6-second post-polish multi-action bar (`[用原稿] [精简] [结构化] [丰富]`)
        val activeRevert = voiceRevertOffer?.takeUnless { it.isExpired(SystemClock.uptimeMillis()) }
        if (voiceRevertOffer != null && activeRevert == null) {
            voiceRevertOffer = null
            lastRevertPolishStyle = PolishStyle.NATURAL
        }
        if (!drawerVisible && activeRevert != null) {
            keyboard.topStrip.showIdle(
                statusDotColor = hostStatusColor(),
                clipLabel = null,
                clipExtractedUrl = null,
                canPolish = false,
                revertLabel = activeRevert.pillLabel,
                revertStyle = lastRevertPolishStyle,
                revertSameText = activeRevert.finalText == activeRevert.rawText
            )
            return
        }

        // Priority 4: Chinese post-commit OR cursor-context associations, OR English suggestions
        if (!drawerVisible && keyboard.isLettersPage) {
            val assocItems = when {
                session.chinese && session.allChoices.isNotEmpty() -> session.allChoices
                session.chinese && contextAssociations.isNotEmpty() -> contextAssociations
                else -> emptyList()
            }
            val assocPending = session.chinese && (session.previous.isNotEmpty() || contextAssocTask != null) &&
                dismissedContextAssocTail.isEmpty()
            if (assocItems.isNotEmpty() || assocPending) {
                val resetKey = if (session.allChoices.isNotEmpty()) {
                    "assoc:${session.generation}"
                } else {
                    "ctx:$contextAssocGen:$lastContextAssocTail"
                }
                keyboard.topStrip.showCandidates(
                    items = assocItems,
                    composing = false,
                    previewText = "",
                    barOnly = false,
                    showLeftDrawerBtn = true,
                    scrollResetKey = resetKey,
                    isEnglishMode = false,
                    allowExpand = false,
                    isStale = assocItems.isEmpty()
                )
                return
            }
            if (!session.chinese && input.englishSuggestions.isNotEmpty()) {
                keyboard.topStrip.showCandidates(
                    items = input.englishSuggestions,
                    composing = false,
                    previewText = "",
                    barOnly = false,
                    showLeftDrawerBtn = true,
                    scrollResetKey = "en:${input.englishSuggestions.firstOrNull()?.generation ?: 0L}",
                    isEnglishMode = true,
                    allowExpand = false
                )
                return
            }
        }

        // Priority 5 & 6: Synced clipboard offer / local clipboard quick-paste capsule OR minimal idle toolbar
        val syncedOffer = activeSyncedClipOffer()
        val syncedLabel = syncedOffer?.let {
            SyncedClipboardStore.formatCapsuleLabel(
                originName = it.originName,
                preview = it.preview,
                text = it.text,
                maxPreviewChars = if (keyboard.landscape) 16 else 22
            )
        }
        keyboard.topStrip.showIdle(
            statusDotColor = hostStatusColor(),
            clipLabel = clipPromptLabel,
            clipExtractedUrl = clipPromptExtractedUrl,
            syncedClipLabel = syncedLabel,
            canPolish = canShowInlinePolish()
        )
    }

    // ---- Quick Drawer Panel (deduplicated 2×3 wide tool deck + host picker + clipboard sheet) ----

    private fun chooseHost(id: String) {
        choice = id
        prefs.edit().putString("keyboardChoice", id).apply()
        returnToTyping()
    }

    internal fun openMainAppSettings() {
        val deepLink = Intent(Intent.ACTION_VIEW, Uri.parse("mypeless-remote://keyboard-settings"))
            .setPackage(packageName)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        val launched = runCatching { startActivity(deepLink) }.isSuccess
        if (!launched) {
            val launch = packageManager.getLaunchIntentForPackage(packageName)
                ?.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            if (launch != null) runCatching { startActivity(launch) }
        }
    }

    private fun renderDrawer() {
        when (drawerSubPage) {
            DrawerSubPage.GRID -> renderDrawerGrid()
            DrawerSubPage.HOSTS -> renderDrawerHosts()
            DrawerSubPage.CLIPBOARD -> renderDrawerClipboard()
        }
    }

    /**
     * Toast-free clipboard availability check for the 2x3 drawer card subtitle.
     * Reuses the already-cached clip state or checks primaryClipDescription MIME types
     * without reading primaryClip (preserving zero Android 12+ repeated clipboard Toasts).
     */
    private fun inspectDrawerClipboardBadge(): Pair<Boolean, Boolean> {
        if (input.session.secure) return false to false
        val hasLink = !cachedClipExtractedUrl.isNullOrEmpty()
        if (hasLink) return true to true
        if (!cachedClipText.isNullOrBlank() || cachedClipSensitive) return false to true
        val desc = runCatching { clipboard?.primaryClipDescription }.getOrNull() ?: return false to false
        val hasTextMime = (0 until desc.mimeTypeCount).any { idx ->
            val mime = desc.getMimeType(idx)
            mime.startsWith("text/") ||
                mime == ClipDescription.MIMETYPE_TEXT_PLAIN ||
                mime == ClipDescription.MIMETYPE_TEXT_HTML
        }
        return false to hasTextMime
    }

    private fun renderDrawerGrid() {
        with(keyboard) {
            drawerPanel.removeAllViews()
            val gap = dp(if (landscape) 6 else 8)
            val badgeSizePx = dp(if (landscape) 28 else 34)
            val badgeRadiusDp = if (landscape) 8 else 10
            val iconSizeDp = if (landscape) 18 else 20

            fun addToolCard(
                row: LinearLayout,
                title: String,
                subtitle: String,
                icon: android.graphics.drawable.Drawable,
                badgeFill: Int,
                badgeBorder: Int = android.graphics.Color.TRANSPARENT,
                subtitleColor: Int = secondaryInk,
                active: Boolean = false,
                addStartMargin: Boolean = false,
                onClick: () -> Unit
            ) {
                val card = LinearLayout(context).apply {
                    orientation = LinearLayout.VERTICAL
                    gravity = Gravity.CENTER
                    background = flatRipple(
                        fill = if (active) accentSoft else cardBg,
                        radiusDp = 14,
                        hInsetDp = 0f,
                        vInsetDp = 0f,
                        border = if (active) accent else cardBorder,
                        borderWidthDp = if (active) 0.75f else 0.5f
                    )
                    setPadding(dp(6), dp(if (landscape) 5 else 8), dp(6), dp(if (landscape) 5 else 8))
                    setOnClickListener {
                        performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                        playKeySound()
                        onClick()
                    }
                }
                val iconBadge = android.widget.FrameLayout(context).apply {
                    background = cardDrawable(
                        fill = badgeFill,
                        border = badgeBorder,
                        radiusDp = badgeRadiusDp,
                        borderWidthDp = 0.5f
                    )
                    val iv = ImageView(context).apply {
                        scaleType = ImageView.ScaleType.CENTER
                        setImageDrawable(icon)
                    }
                    addView(
                        iv,
                        android.widget.FrameLayout.LayoutParams(
                            ViewGroup.LayoutParams.MATCH_PARENT,
                            ViewGroup.LayoutParams.MATCH_PARENT,
                            Gravity.CENTER
                        )
                    )
                }
                val titleView = label(title).apply {
                    textSize = if (landscape) 12f else 12.5f
                    typeface = mediumTypeface
                    setTextColor(if (active) accentText else ink)
                    setSingleLine()
                    ellipsize = TextUtils.TruncateAt.END
                }
                card.addView(iconBadge, LinearLayout.LayoutParams(badgeSizePx, badgeSizePx))
                card.addView(
                    titleView,
                    LinearLayout.LayoutParams(
                        ViewGroup.LayoutParams.WRAP_CONTENT,
                        ViewGroup.LayoutParams.WRAP_CONTENT
                    ).apply {
                        topMargin = dp(if (landscape) 4 else 6)
                    }
                )
                if (!landscape) {
                    val subtitleView = label(subtitle).apply {
                        textSize = 10.5f
                        typeface = android.graphics.Typeface.DEFAULT
                        setTextColor(if (active) accentText else subtitleColor)
                        setSingleLine()
                        ellipsize = TextUtils.TruncateAt.END
                    }
                    card.addView(
                        subtitleView,
                        LinearLayout.LayoutParams(
                            ViewGroup.LayoutParams.WRAP_CONTENT,
                            ViewGroup.LayoutParams.WRAP_CONTENT
                        ).apply {
                            topMargin = dp(2)
                        }
                    )
                }
                row.addView(card, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.MATCH_PARENT, 1f).apply {
                    if (addStartMargin) marginStart = gap
                })
            }

            val (clipHasLink, clipHasContent) = inspectDrawerClipboardBadge()
            val oneHandActive = oneHandedMode != OneHandedMode.NORMAL
            val numpadActive = isNumpadPage

            fun bindCard(row: LinearLayout, id: DrawerToolId, addStartMargin: Boolean) {
                when (id) {
                    DrawerToolId.CLIPBOARD -> addToolCard(
                        row = row,
                        title = "剪贴板",
                        subtitle = IMEDrawerSpec.clipboardSubtitle(clipHasLink, clipHasContent),
                        icon = MypelessClipboardDrawable(
                            baseColor = if (clipHasLink) indigoInk else ink,
                            density = dpf(1f),
                            sizeDp = iconSizeDp,
                            hasLink = clipHasLink,
                            linkAccentColor = indigoInk
                        ),
                        badgeFill = if (clipHasLink) indigoBg else tileSlateBg,
                        badgeBorder = if (clipHasLink) indigoBorder else android.graphics.Color.TRANSPARENT,
                        subtitleColor = if (clipHasLink) indigoInk else secondaryInk,
                        addStartMargin = addStartMargin
                    ) {
                        drawerSubPage = DrawerSubPage.CLIPBOARD
                        renderDrawer()
                        refreshTopStrip()
                    }
                    DrawerToolId.AI_POLISH -> addToolCard(
                        row = row,
                        title = "AI 润色",
                        subtitle = "润色当前句",
                        icon = MypelessSparkDrawable(indigoInk, dpf(1f), iconSizeDp),
                        badgeFill = indigoBg,
                        badgeBorder = indigoBorder,
                        addStartMargin = addStartMargin
                    ) {
                        submit(polish = true)
                    }
                    DrawerToolId.SWITCH_IME -> addToolCard(
                        row = row,
                        title = "切换输入法",
                        subtitle = "系统选择器",
                        icon = MypelessSwitchIMEDrawable(voiceMintIcon, dpf(1f), iconSizeDp),
                        badgeFill = voiceMintBg,
                        badgeBorder = voiceMintBorder,
                        addStartMargin = addStartMargin
                    ) {
                        showSystemImePicker()
                    }
                    DrawerToolId.ONE_HANDED -> addToolCard(
                        row = row,
                        title = "单手模式",
                        subtitle = IMEDrawerSpec.oneHandedSubtitle(oneHandedMode),
                        icon = MypelessOneHandedDrawable(
                            baseColor = if (oneHandActive) accentText else ink,
                            mode = oneHandedMode,
                            density = dpf(1f),
                            sizeDp = iconSizeDp
                        ),
                        badgeFill = if (oneHandActive) tileBlueBg else tileSlateBg,
                        active = oneHandActive,
                        addStartMargin = addStartMargin
                    ) {
                        setOneHandedMode(oneHandedMode.next())
                    }
                    DrawerToolId.NUMPAD -> addToolCard(
                        row = row,
                        title = "数字键盘",
                        subtitle = IMEDrawerSpec.numpadSubtitle(numpadActive),
                        icon = MypelessNumpadDrawable(
                            baseColor = if (numpadActive) accentText else ink,
                            density = dpf(1f),
                            sizeDp = iconSizeDp
                        ),
                        badgeFill = if (numpadActive) tileBlueBg else tileSlateBg,
                        active = numpadActive,
                        addStartMargin = addStartMargin
                    ) {
                        val wasNumpad = isNumpadPage
                        returnToTyping()
                        if (wasNumpad) openLetters() else openNumpad()
                    }
                    DrawerToolId.HIDE_KEYBOARD -> addToolCard(
                        row = row,
                        title = "收起键盘",
                        subtitle = "隐藏键盘",
                        icon = MypelessHideKeyboardDrawable(ink, dpf(1f), iconSizeDp),
                        badgeFill = tileSlateBg,
                        addStartMargin = addStartMargin
                    ) {
                        clearComposingText(erase = true)
                        input.cancel()
                        requestHideSelf(0)
                    }
                }
            }

            // Row 1: 剪贴板, AI 润色, 切换输入法
            val row1 = LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
            }
            IMEDrawerSpec.ROW_1.forEachIndexed { idx, toolId ->
                bindCard(row1, toolId, addStartMargin = idx > 0)
            }
            drawerPanel.addView(row1, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f))

            // Row 2: 单手模式, 数字键盘, 收起键盘
            val row2 = LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
            }
            IMEDrawerSpec.ROW_2.forEachIndexed { idx, toolId ->
                bindCard(row2, toolId, addStartMargin = idx > 0)
            }
            drawerPanel.addView(row2, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f).apply {
                topMargin = gap
            })
        }
    }

    private fun renderDrawerClipboard() {
        with(keyboard) {
            drawerPanel.removeAllViews()
            val cm = clipboard
            val desc = runCatching { cm?.primaryClipDescription }.getOrNull()
            val isSensitive = desc != null && isSensitiveClip(desc)
            val clipText: String? = if (input.session.secure || isSensitive) {
                null
            } else {
                runCatching {
                    val clip = cm?.primaryClip ?: return@runCatching null
                    if (clip.itemCount <= 0) return@runCatching null
                    clip.getItemAt(0)?.coerceToText(this@MypelessIME)?.toString()?.take(CLIP_MAX_CHARS)
                }.getOrNull()?.takeIf { it.isNotBlank() }
            }
            val extracted = clipText?.let { ClipboardLinkExtractor.extract(it) }
            val mixedUrl = if (extracted != null && !extracted.isPureUrl) extracted.url else null

            val previewCard = LinearLayout(context).apply {
                orientation = LinearLayout.VERTICAL
                background = cardDrawable(fill = cardBg, border = cardBorder, radiusDp = 14)
                setPadding(dp(12), dp(10), dp(12), dp(10))
            }
            val headerText = when {
                isSensitive -> "剪贴板 · 敏感内容"
                mixedUrl != null -> "已识别分享链接"
                clipText != null -> "剪贴板内容"
                else -> "剪贴板为空"
            }
            previewCard.addView(label(headerText).apply {
                gravity = Gravity.CENTER_VERTICAL or Gravity.START
                textSize = 12f
                typeface = mediumTypeface
                setTextColor(if (mixedUrl != null) accentText else secondaryInk)
            }, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))

            val bodyPreview = when {
                isSensitive -> "🔒 系统已隐藏敏感内容，点击下方按钮后直接粘贴"
                mixedUrl != null -> "$mixedUrl\n\n原文：${clipText.orEmpty().trim().replace(Regex("\\s+"), " ").take(120)}"
                clipText != null -> clipText.trim().take(240)
                else -> "复制文字或分享链接后，可在此一键粘贴或提取纯链接"
            }
            val previewScroll = ScrollView(context).apply {
                addView(label(bodyPreview).apply {
                    gravity = Gravity.START
                    textSize = 13.5f
                    setLineSpacing(0f, 1.2f)
                    setTextColor(if (clipText != null || isSensitive) ink else secondaryInk)
                })
            }
            previewCard.addView(previewScroll, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f).apply {
                topMargin = dp(4)
            })
            drawerPanel.addView(previewCard, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f).apply {
                bottomMargin = dp(6)
            })

            val actions = LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
            }
            panelButton(actions, "← 返回", weight = 1f) {
                drawerSubPage = DrawerSubPage.GRID
                renderDrawer()
                refreshTopStrip()
            }
            if (mixedUrl != null) {
                panelButton(actions, "仅粘链接", weight = 1.6f, highlighted = true) {
                    returnToTyping()
                    input.settle {
                        currentInputConnection?.commitText(mixedUrl, 1)
                        resetComposingTracking()
                        refreshTopStrip()
                    }
                }
                panelButton(actions, "粘贴原文", weight = 1.2f) {
                    pasteFromDrawer()
                }
            } else {
                val pasteTitle = if (isSensitive) "粘贴敏感内容" else "一键粘贴"
                panelButton(actions, pasteTitle, weight = 2f, highlighted = clipText != null || isSensitive) {
                    pasteFromDrawer()
                }
            }
            drawerPanel.addView(actions, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, dp(if (landscape) 36 else 44)))
        }
    }

    private fun renderDrawerHosts() {
        with(keyboard) {
            drawerPanel.removeAllViews()

            // Back + Auto / Refresh bar
            val controls = LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
                setPadding(0, 0, 0, dp(4))
            }
            panelButton(controls, "← 返回", weight = 1f) {
                drawerSubPage = DrawerSubPage.GRID
                renderDrawer()
                refreshTopStrip()
            }
            val autoLabel = if (choice.isNotEmpty()) "已固定 · 恢复自动跟随" else "自动 · 跟随宿主"
            panelButton(controls, autoLabel, weight = 2.1f, highlighted = choice.isEmpty()) {
                chooseHost("")
            }
            panelButton(controls, "刷新", weight = 0.9f) {
                discover()
                renderDrawer()
            }
            drawerPanel.addView(controls, LinearLayout.LayoutParams(-1, dp(if (landscape) 34 else 42)))

            // Scrollable paired hosts list
            val list = LinearLayout(context).apply {
                orientation = LinearLayout.VERTICAL
                setPadding(dp(2), dp(2), dp(2), dp(2))
            }
            drawerPanel.addView(
                ScrollView(context).apply { addView(list) },
                LinearLayout.LayoutParams(-1, 0, 1f)
            )
            if (routes.isEmpty()) {
                list.addView(label("请先在 Mypeless 主 App 中配对电脑").apply {
                    textSize = 13.5f
                    setTextColor(secondaryInk)
                }, -1, dp(72))
                return
            }
            val offline = routes.distinctBy { it.id }.filter { host -> online.none { it.id == host.id } }
            for (host in online + offline) {
                val isOnline = host in online
                val isSelected = host.id == choice
                val statusText = if (isOnline) "${host.latency} ms" else if (pending > 0) "探测中" else "离线"
                val dotColor = if (isOnline) statusOnline else if (pending > 0) statusScanning else statusOffline
                val item = LinearLayout(context).apply {
                    gravity = Gravity.CENTER_VERTICAL
                    background = flatRipple(
                        fill = if (isSelected) accentSoft else cardBg,
                        radiusDp = 12,
                        hInsetDp = 1f,
                        vInsetDp = 3f,
                        border = if (isSelected) accent else cardBorder
                    )
                    setPadding(dp(12), dp(6), dp(12), dp(6))
                    setOnClickListener {
                        performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                        chooseHost(host.id)
                    }
                }
                val title = label(host.name).apply {
                    gravity = Gravity.CENTER_VERTICAL or Gravity.START
                    textSize = 14f
                    typeface = mediumTypeface
                    setSingleLine()
                    ellipsize = TextUtils.TruncateAt.END
                    compoundDrawablePadding = dp(8)
                    setCompoundDrawables(dotDrawable(dotColor), null, null, null)
                }
                val ip = label(host.ip).apply {
                    gravity = Gravity.CENTER_VERTICAL or Gravity.START
                    textSize = 12f
                    setTextColor(secondaryInk)
                    setSingleLine()
                    setPadding(dp(8), 0, dp(8), 0)
                }
                val latency = label(statusText).apply {
                    gravity = Gravity.CENTER_VERTICAL or Gravity.END
                    textSize = 12f
                    typeface = mediumTypeface
                    setTextColor(dotColor)
                }
                item.addView(title, LinearLayout.LayoutParams(0, -2, 1f))
                item.addView(ip, LinearLayout.LayoutParams(-2, -2))
                item.addView(latency, LinearLayout.LayoutParams(-2, -2))
                list.addView(item, -1, dp(if (landscape) 38 else 44))
            }
        }
    }

    // ---- Scheme B Inline Voice Caption + Unified Recovery Bar (occupies fixed bodyHeight, zero jump) ----

    private fun clearVoiceComposingSpan(erase: Boolean) {
        if (!voiceComposingActive) {
            lastVoiceComposingText = ""
            voiceComposingConnection = null
            return
        }
        val targetConn = voiceComposingConnection
        voiceComposingActive = false
        lastVoiceComposingText = ""
        voiceComposingConnection = null
        if (!erase) return
        val ic = currentInputConnection
        if (ic != null && ic === targetConn) {
            selfComposingUntilMs = SystemClock.uptimeMillis() + SELF_COMPOSING_GUARD_MS
            runCatching {
                ic.setComposingText("", 1)
                ic.finishComposingText()
            }
        }
    }

    private fun detachVoiceInline(reason: String) {
        if (voiceInlineDetached) return
        voiceInlineDetached = true
        voiceDetachReason = reason
        voiceComposingActive = false
        lastVoiceComposingText = ""
        voiceComposingConnection = null
        source = null
        lastVoicePanelSignature = ""
        if (voiceVisible) {
            renderVoicePanel()
            refreshTopStrip()
        }
    }

    private fun pushVoiceCaptionToEditorOrPanel() {
        val text = voiceQueue.displayedText
        if (voiceInlineMode && !voiceInlineDetached && !voicePolishMode) {
            val ic = currentInputConnection
            val hasSelectionConflict = ic != null &&
                !runCatching { ic.getSelectedText(0) }.getOrNull().isNullOrEmpty()
            if (ic == null || ic !== source || currentProfile.secure || hasSelectionConflict) {
                detachVoiceInline(if (hasSelectionConflict) "存在选区冲突" else "已切换输入框")
                showVoicePreviewText(text)
                return
            }
            if (text.isNotEmpty() && (!voiceComposingActive || lastVoiceComposingText != text || voiceComposingConnection !== ic)) {
                selfComposingUntilMs = SystemClock.uptimeMillis() + SELF_COMPOSING_GUARD_MS
                val applied = runCatching { ic.setComposingText(text, 1) }.getOrDefault(false)
                if (applied) {
                    voiceComposingActive = true
                    lastVoiceComposingText = text
                    voiceComposingConnection = ic
                } else {
                    detachVoiceInline("当前应用不支持内联字幕")
                    showVoicePreviewText(text)
                    return
                }
            }
            updateInlineStageLabels()
        } else {
            showVoicePreviewText(text)
        }
    }

    private fun updateInlineStageLabels() {
        val hero = voiceHeroLabel
        val sub = voiceSubLabel
        val mirror = voiceMirrorLabel
        if (hero == null || sub == null) return
        val phase = voiceQueue.phase
        val routeName = (activeRoute ?: target())?.name.orEmpty()
        hero.text = when (phase) {
            VoicePhase.CONNECTING -> "正在连接麦克风…"
            VoicePhase.LISTENING -> if (voiceSharedMic) "共享麦克风 · 正在聆听" else "正在聆听 · 请说话"
            VoicePhase.TRANSCRIBING -> "语音识别完成，整理中…"
            VoicePhase.POLISHING -> VoiceModelBadge.formatPolishingBadge(voiceQueue.aiModel, 28)
            else -> voiceStatusText.ifEmpty { "语音输入" }
        }
        hero.setTextColor(if (phase == VoicePhase.POLISHING) keyboard.indigoInk else keyboard.ink)
        sub.text = when (phase) {
            VoicePhase.LISTENING -> "字幕逐字实时写入上方输入框" + if (routeName.isNotEmpty()) " · $routeName" else ""
            VoicePhase.TRANSCRIBING -> "完整原稿已写入输入框"
            VoicePhase.POLISHING -> if (voiceQueue.canSkipPolish) "润色文本正平滑过渡 · 可随时跳过润色" else "正在流式润色…"
            else -> routeName
        }
        if (mirror != null) {
            val caption = voiceQueue.displayedText
            mirror.text = if (caption.isNotEmpty()) caption else "请直接说话，文字将实时出现在输入框中"
            mirror.setTextColor(if (caption.isNotEmpty()) keyboard.secondaryInk else keyboard.statusOffline)
        }
    }

    private fun showVoicePreviewText(text: String) {
        if (!::preview.isInitialized) return
        val display = if (text.isEmpty() && listening) "请说话…" else text
        preview.text = display
        preview.setTextColor(if (display == "请说话…") keyboard.secondaryInk else keyboard.ink)
        val view = scroll
        view.post { view.fullScroll(View.FOCUS_DOWN) }
    }

    private fun renderVoicePanel() {
        if (!::keyboard.isInitialized) return
        drawerVisible = false
        candidateExpanded = false
        voiceVisible = true
        keyboard.setBodyMode(BodyMode.VOICE)

        val phase = voiceQueue.phase
        val isActiveInline = voiceInlineMode && !voiceInlineDetached && !voicePolishMode &&
            (listening || busy) && !permissionNeeded
        val isRecovery = !listening && !busy && !permissionNeeded && result.isNotEmpty()
        val sig = "$isActiveInline|$isRecovery|$listening|$busy|$permissionNeeded|${voiceQueue.canSkipPolish}|$replace|$voicePolishMode|${phase.name}"
        if (sig == lastVoicePanelSignature) {
            if (isActiveInline) updateInlineStageLabels() else showVoicePreviewText(result.ifEmpty { voiceQueue.displayedText })
            refreshTopStrip()
            return
        }
        lastVoicePanelSignature = sig

        with(keyboard) {
            voicePanel.removeAllViews()
            voiceHeroLabel = null
            voiceSubLabel = null
            voiceMirrorLabel = null

            if (isActiveInline) {
                // Clean, calm stage card while captions stream live inside the target app's input field
                val stageCard = LinearLayout(context).apply {
                    orientation = LinearLayout.VERTICAL
                    gravity = Gravity.CENTER
                    background = cardDrawable(
                        fill = cardBg,
                        border = if (phase == VoicePhase.POLISHING) indigoBorder else cardBorder,
                        radiusDp = 14
                    )
                    setPadding(dp(16), dp(if (landscape) 8 else 14), dp(16), dp(if (landscape) 8 else 14))
                }
                val hero = label("").apply {
                    textSize = if (landscape) 14f else 15.5f
                    typeface = mediumTypeface
                    setSingleLine()
                    ellipsize = TextUtils.TruncateAt.END
                }
                val sub = label("").apply {
                    textSize = if (landscape) 11.5f else 12.5f
                    setTextColor(secondaryInk)
                    setSingleLine()
                    ellipsize = TextUtils.TruncateAt.END
                }
                val mirror = label("").apply {
                    textSize = if (landscape) 12f else 13f
                    setTextColor(secondaryInk)
                    maxLines = if (landscape) 1 else 2
                    ellipsize = TextUtils.TruncateAt.START
                    gravity = Gravity.CENTER
                }
                voiceHeroLabel = hero
                voiceSubLabel = sub
                voiceMirrorLabel = mirror
                stageCard.addView(hero, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))
                stageCard.addView(sub, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT).apply {
                    topMargin = dp(4)
                })
                stageCard.addView(mirror, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT).apply {
                    topMargin = dp(if (landscape) 6 else 10)
                })
                voicePanel.addView(stageCard, LinearLayout.LayoutParams(-1, 0, 1f).apply {
                    setMargins(dp(2), dp(2), dp(2), dp(6))
                })
                updateInlineStageLabels()

                val buttons = LinearLayout(context).apply {
                    orientation = LinearLayout.HORIZONTAL
                    gravity = Gravity.CENTER_VERTICAL
                }
                voicePanel.addView(buttons, LinearLayout.LayoutParams(-1, dp(if (landscape) 40 else 48)))
                panelButton(buttons, "取消", weight = 1f) { cancelVoiceAndReturn() }
                when {
                    listening -> panelButton(buttons, "停止说话", weight = 2f, dangerTone = true) { stop() }
                    voiceQueue.canSkipPolish -> panelButton(buttons, "跳过润色 · 直接上屏", weight = 2f, highlighted = true) { skipPolish() }
                    else -> panelButton(buttons, if (phase == VoicePhase.POLISHING) "正在润色…" else "正在识别…", weight = 2f) {}.apply {
                        isEnabled = false
                        alpha = 0.45f
                    }
                }
            } else {
                // Recovery / Detached / Standalone Polish / Error preview card + Clean Recovery Bar
                preview = label("").apply {
                    gravity = Gravity.START
                    textSize = if (landscape) 14f else 15f
                    setLineSpacing(0f, 1.25f)
                    setPadding(dp(12), dp(10), dp(12), dp(10))
                }
                scroll = ScrollView(context).apply {
                    isFillViewport = true
                    background = cardDrawable(radiusDp = 12)
                    addView(preview)
                }
                voicePanel.addView(scroll, LinearLayout.LayoutParams(-1, 0, 1f).apply {
                    setMargins(dp(2), dp(2), dp(2), dp(6))
                })
                showVoicePreviewText(result.ifEmpty { voiceQueue.displayedText })

                val buttons = LinearLayout(context).apply {
                    orientation = LinearLayout.HORIZONTAL
                    gravity = Gravity.CENTER_VERTICAL
                }
                voicePanel.addView(buttons, LinearLayout.LayoutParams(-1, dp(if (landscape) 40 else 48)))
                when {
                    permissionNeeded -> {
                        panelButton(buttons, "放弃", weight = 1f) { returnToTyping() }
                        panelButton(buttons, "麦克风设置", weight = 2f, highlighted = true) {
                            val intent = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName"))
                            runCatching { startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
                                .onFailure { voice("请打开系统设置 → 应用 → Mypeless → 权限") }
                        }
                    }
                    listening -> {
                        panelButton(buttons, "取消", weight = 1f) { cancelVoiceAndReturn() }
                        panelButton(buttons, "停止录音", weight = 2f, dangerTone = true) { stop() }
                    }
                    busy -> {
                        panelButton(buttons, "取消", weight = 1f) { cancelVoiceAndReturn() }
                        if (voiceQueue.canSkipPolish) {
                            panelButton(buttons, "跳过润色", weight = 2f, highlighted = true) { skipPolish() }
                        } else {
                            panelButton(buttons, if (phase == VoicePhase.POLISHING) "正在润色…" else "处理中…", weight = 2f) {}.apply {
                                isEnabled = false
                                alpha = 0.45f
                            }
                        }
                    }
                    isRecovery -> {
                        // Clean Recovery Bar: Primary「插入」(or「替换原文」) + Secondary「复制」+「放弃」
                        val primaryTitle = if (voicePolishMode && replace) "替换原文" else "插入"
                        panelButton(buttons, primaryTitle, weight = 1.6f, highlighted = true) { insertRecoveryResult() }
                        panelButton(buttons, "复制", weight = 1.0f) { copyVoiceResult() }
                        panelButton(buttons, "放弃", weight = 0.85f) { returnToTyping() }
                    }
                    else -> {
                        panelButton(buttons, "放弃", weight = 1f) { returnToTyping() }
                        panelButton(buttons, "选择电脑", weight = 2f, highlighted = true) { openDrawer(DrawerSubPage.HOSTS) }
                    }
                }
            }
        }
        refreshTopStrip()
    }

    private fun voice(message: String, text: String = result) {
        voiceStatusText = message
        if (text.isNotEmpty() && result.isEmpty()) {
            voiceQueue.markRecovery(text)
        } else if (result.isEmpty() && !busy && !listening) {
            voiceQueue.markError()
        }
        lastVoicePanelSignature = ""
        renderVoicePanel()
    }

    private fun stop() {
        listening = false
        recording?.stop()
        if (voiceQueue.phase == VoicePhase.LISTENING || voiceQueue.phase == VoicePhase.CONNECTING) {
            voiceQueue.onStreamEvent(VoiceStreamEvent.PhaseTranscribing(""))
        }
        voiceStatusText = "正在识别…"
        lastVoicePanelSignature = ""
        renderVoicePanel()
    }

    private fun skipPolish() {
        val raw = voiceQueue.skipPolish() ?: return
        generation++
        stopVoiceTimers()
        voiceCancelHandle?.cancel()
        voiceCancelHandle = null
        recording?.cancel()
        recording = null
        busy = false
        listening = false
        handleVoiceCompletion(VoiceFinalResult(text = raw, rawText = raw, aiModel = "", polished = false))
    }

    private fun password(info: EditorInfo): Boolean =
        InputFieldProfile.classify(info.inputType).secure

    private fun submit(
        polish: Boolean,
        polishStyle: String = PolishStyle.NATURAL,
        overrideRawText: String? = null,
        overrideReplaceTarget: String? = null,
        overrideConnection: InputConnection? = null
    ) {
        if (busy) return
        input.voice { startVoice(polish, polishStyle, overrideRawText, overrideReplaceTarget, overrideConnection) }
    }

    private fun startVoice(
        polish: Boolean,
        polishStyle: String = PolishStyle.NATURAL,
        overrideRawText: String? = null,
        overrideReplaceTarget: String? = null,
        overrideConnection: InputConnection? = null
    ) {
        if (busy) return
        val editor = currentInputEditorInfo ?: return
        if (password(editor)) return voice("密码框不支持远程输入")
        val connection = overrideConnection ?: currentInputConnection ?: return
        val proxyReady = HostComputeBridge.isProxyReady()
        val route = activeRoute ?: target()
        if (route == null && !proxyReady) {
            if (pending > 0) {
                voice("正在连接电脑…")
                val waitTicket = generation
                main.postDelayed({
                    if (generation != waitTicket || busy) return@postDelayed
                    if (activeRoute != null || target() != null || HostComputeBridge.isProxyReady()) {
                        startVoice(polish, polishStyle, overrideRawText, overrideReplaceTarget, overrideConnection)
                    } else if (pending == 0) {
                        voice("请先选择在线电脑")
                    }
                }, 450L)
                return
            }
            return voice("请先选择在线电脑")
        }

        val normalizedStyle = if (polish) PolishStyle.normalize(polishStyle) else PolishStyle.NATURAL
        dismissVoiceRevertOffer(refresh = false)
        val selection = runCatching { connection.getSelectedText(0)?.toString().orEmpty() }.getOrDefault("")
        if (overrideRawText != null && overrideReplaceTarget != null && overrideConnection != null) {
            source = overrideConnection
            selected = false
            before = overrideReplaceTarget
            polishRawSource = overrideRawText
            replace = true
            autoApplyRepolish = true
        } else {
            autoApplyRepolish = false
            if (result.isEmpty()) {
                source = connection
                selected = selection.isNotEmpty()
                before = if (selected) selection else connection.getTextBeforeCursor(2048, 0)?.toString().orEmpty()
                replace = polish || selected
                if (polish && before.isBlank()) return voice("请选中文字或把光标放在文字末尾")
                polishRawSource = if (polish) before else ""
            }
        }

        val inputText = overrideRawText ?: result.ifEmpty { before }
        val ticket = ++generation
        fun update(block: () -> Unit) {
            main.post { if (generation == ticket) block() }
        }

        activeRoute = route
        busy = true
        permissionNeeded = false
        voicePolishMode = polish
        pendingPolishStyle = normalizedStyle
        voiceSharedMic = false
        voiceDetachReason = ""
        voiceInlineMode = VoiceInlinePolicy.canStartInline(
            secure = false,
            polishMode = polish,
            selectedText = selection
        )
        voiceInlineDetached = !voiceInlineMode
        if (!voiceInlineMode && !polish && selected) {
            voiceDetachReason = "存在选区"
        }

        val cancelHandle = ComputeCancelHandle()
        voiceCancelHandle = cancelHandle

        if (polish) {
            voiceQueue.startDirectPolish(inputText)
        } else {
            voiceQueue.startConnecting()
        }
        startVoiceTimer()
        lastVoicePanelSignature = ""
        renderVoicePanel()

        val phone = mypelessDeviceName(this)
        val app = editor.packageName.orEmpty()
        val onStreamEvent: (VoiceStreamEvent) -> Unit = { event ->
            update {
                val prevPhase = voiceQueue.phase
                val immediateChanged = voiceQueue.onStreamEvent(event)
                if (event is VoiceStreamEvent.PhaseTranscribing || event is VoiceStreamEvent.PhasePolishing) {
                    if (prevPhase != voiceQueue.phase) {
                        voiceStageStartedAtMs = SystemClock.uptimeMillis()
                        lastVoicePanelSignature = ""
                        renderVoicePanel()
                    } else {
                        refreshTopStrip()
                    }
                }
                if (immediateChanged) {
                    pushVoiceCaptionToEditorOrPanel()
                }
                scheduleVoicePopIfNeeded()
            }
        }

        val capture = if (polish) null else IMERecording(
            route = route,
            app = app,
            phone = phone,
            canRecord = checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED,
            cancelHandle = cancelHandle,
            started = { shared ->
                update {
                    if (!voiceLiveLogged && voiceTapElapsedMs > 0L) {
                        voiceLiveLogged = true
                        val elapsedMs = android.os.SystemClock.elapsedRealtime() - voiceTapElapsedMs
                        android.util.Log.i("MypelessMicTiming", "scenario=fromIME event=micLive shared=$shared elapsed=${elapsedMs}ms")
                    }
                    listening = true
                    voiceSharedMic = shared
                    voiceQueue.startListening()
                    startVoiceTimer()
                    lastVoicePanelSignature = ""
                    renderVoicePanel()
                }
            },
            preview = { partial ->
                update {
                    if (listening) {
                        val immediate = voiceQueue.onLivePreview(partial)
                        if (immediate) pushVoiceCaptionToEditorOrPanel()
                        scheduleVoicePopIfNeeded()
                    }
                }
            },
            finishing = {
                update {
                    if (listening) stop()
                }
            },
            onEvent = onStreamEvent,
            proxySubmit = if (proxyReady) { audio ->
                HostComputeBridge.submitDictate(audio, app, phone, cancelHandle, onStreamEvent)
            } else null
        )
        recording = capture
        thread(name = "mypeless-voice-stream") {
            val response = runCatching {
                if (capture != null) {
                    capture.run()
                } else {
                    if (normalizedStyle.isEmpty() && proxyReady) {
                        val proxied = HostComputeBridge.submitPolish(inputText, app, phone, cancelHandle, onStreamEvent)
                        if (proxied != null && proxied.text.isNotBlank()) return@runCatching proxied
                    }
                    if (route != null) {
                        return@runCatching route.polishStream(inputText, app, phone, cancelHandle, onStreamEvent, normalizedStyle)
                    }
                    if (proxyReady) {
                        val proxied = HostComputeBridge.submitPolish(inputText, app, phone, cancelHandle, onStreamEvent)
                        if (proxied != null && proxied.text.isNotBlank()) return@runCatching proxied
                    }
                    error("Host offline")
                }
            }
            update {
                recording = null
                voiceCancelHandle = null
                busy = false
                listening = false
                stopVoiceTimers()
                val finalRes = response.getOrNull()
                if (finalRes != null && finalRes.text.isNotBlank()) {
                    handleVoiceCompletion(finalRes)
                } else {
                    if (voiceTapElapsedMs > 0L) {
                        val elapsedMs = android.os.SystemClock.elapsedRealtime() - voiceTapElapsedMs
                        android.util.Log.i("MypelessMicTiming", "scenario=fromIME event=rollback elapsed=${elapsedMs}ms")
                        voiceTapElapsedMs = 0L
                        voiceLiveLogged = false
                    }
                    clearVoiceComposingSpan(erase = true)
                    permissionNeeded = response.exceptionOrNull() is SecurityException
                    if (result.isEmpty()) activeRoute = null
                    voiceQueue.markError()
                    voice(
                        when {
                            permissionNeeded -> "请在权限中允许 Mypeless 使用麦克风"
                            polish -> "润色失败，请检查电脑的 AI 设置"
                            else -> "识别失败，请检查麦克风或电脑连接"
                        }
                    )
                }
            }
        }
    }

    private fun handleVoiceCompletion(finalRes: VoiceFinalResult) {
        stopVoiceTimers()
        val finalText = finalRes.text
        val rawText = finalRes.rawText.ifBlank { voiceQueue.rawText }
        val aiModel = finalRes.aiModel.ifBlank { voiceQueue.aiModel }
        val polished = finalRes.polished
        voiceQueue.onStreamEvent(
            VoiceStreamEvent.Completed(
                ok = true,
                text = finalText,
                rawText = rawText,
                aiModel = aiModel,
                polished = polished
            )
        )

        if (voiceInlineMode && !voiceInlineDetached && !voicePolishMode) {
            val ic = currentInputConnection
            val hasSelectionConflict = ic != null &&
                !runCatching { ic.getSelectedText(0) }.getOrNull().isNullOrEmpty()
            if (ic != null && ic === source && !currentProfile.secure && !hasSelectionConflict) {
                selfComposingUntilMs = SystemClock.uptimeMillis() + SELF_COMPOSING_GUARD_MS
                val committed = runCatching { ic.commitText(finalText, 1) }.getOrDefault(false)
                if (committed) {
                    voiceComposingActive = false
                    lastVoiceComposingText = ""
                    voiceComposingConnection = null
                    val offer = VoiceRevertPolicy.create(
                        finalText = finalText,
                        rawText = rawText,
                        aiModel = aiModel,
                        polished = polished,
                        nowMs = SystemClock.uptimeMillis(),
                        connectionToken = System.identityHashCode(ic)
                    )
                    returnToTyping()
                    if (offer != null) {
                        voiceRevertOffer = offer
                        main.removeCallbacks(voiceRevertExpiryRunnable)
                        main.postDelayed(voiceRevertExpiryRunnable, VoiceRevertPolicy.TTL_MS)
                        refreshTopStrip()
                    }
                    return
                }
            }
            // Connection changed, selection conflicted, or commit failed: never pollute new box; show recovery bar.
            clearVoiceComposingSpan(erase = true)
            voiceInlineDetached = true
            if (voiceDetachReason.isEmpty()) {
                voiceDetachReason = if (hasSelectionConflict) "存在选区冲突" else "已切换输入框"
            }
        }

        // In-place re-polish from post-polish revert bar: verify editor still matches previous polished text.
        if (voicePolishMode && autoApplyRepolish && replace) {
            val ic = currentInputConnection
            val sel = ic?.let { runCatching { it.getSelectedText(0)?.toString() }.getOrNull() }.orEmpty()
            val curBefore = ic?.let { runCatching { it.getTextBeforeCursor(before.length, 0)?.toString() }.getOrNull() }.orEmpty()
            if (ic != null && ic === source && !currentProfile.secure && sel.isEmpty() &&
                before.isNotEmpty() && curBefore.endsWith(before)
            ) {
                val now = SystemClock.uptimeMillis()
                val replaced = if (finalText == before) {
                    true
                } else {
                    selfComposingUntilMs = now + SELF_COMPOSING_GUARD_MS
                    runCatching {
                        ic.beginBatchEdit()
                        try {
                            if (!ic.deleteSurroundingText(before.length, 0)) {
                                false
                            } else if (!ic.commitText(finalText, 1)) {
                                ic.commitText(before, 1)
                                false
                            } else {
                                true
                            }
                        } finally {
                            ic.endBatchEdit()
                        }
                    }.getOrDefault(false)
                }
                if (replaced) {
                    val offer = createTextPolishRevertOffer(
                        finalText = finalText,
                        rawText = polishRawSource.ifEmpty { rawText },
                        aiModel = aiModel,
                        nowMs = now,
                        connectionToken = System.identityHashCode(ic)
                    )
                    val appliedStyle = pendingPolishStyle
                    resetComposingTracking()
                    returnToTyping()
                    if (offer != null) {
                        voiceRevertOffer = offer
                        lastRevertPolishStyle = appliedStyle
                        main.removeCallbacks(voiceRevertExpiryRunnable)
                        main.postDelayed(voiceRevertExpiryRunnable, VoiceRevertPolicy.TTL_MS)
                        refreshTopStrip()
                    }
                    return
                }
            }
            // Safety fallback: editor changed while re-polishing; never overwrite user edits.
            autoApplyRepolish = false
        }

        // Detached / Selection-conflict / Direct Polish -> Clean Recovery Bar (插入 + 复制 + 放弃)
        result = finalText
        voiceQueue.markRecovery(finalText)
        lastVoicePanelSignature = ""
        renderVoicePanel()
    }

    private fun copyVoiceResult() {
        val text = result
        if (text.isNotEmpty()) {
            runCatching {
                clipboard?.setPrimaryClip(ClipData.newPlainText("Mypeless", text))
                // Suppress redundant quick-paste prompt for the text the user just explicitly copied.
                val desc = clipboard?.primaryClipDescription
                if (desc != null) {
                    lastHandledClipKey = clipDescriptionTimestamp(desc)
                }
                clearSensitiveClipCache()
            }
            Toast.makeText(this, "已复制到剪贴板", Toast.LENGTH_SHORT).show()
        }
        returnToTyping()
    }

    private fun insertRecoveryResult() {
        val connection = currentInputConnection ?: return
        if (currentProfile.secure) return voice("密码框不支持远程输入")

        if (voicePolishMode && replace) {
            val selection = connection.getSelectedText(0)?.toString().orEmpty()
            val matches = if (selected) {
                selection == before
            } else {
                selection.isEmpty() && before.isNotEmpty() &&
                    connection.getTextBeforeCursor(before.length, 0)?.toString().orEmpty().endsWith(before)
            }
            if (connection !== source || !matches) return voice("光标或文字已改变，可点击复制或重试")
            val now = SystemClock.uptimeMillis()
            if (selected || result != before) {
                selfComposingUntilMs = now + SELF_COMPOSING_GUARD_MS
                connection.beginBatchEdit()
                try {
                    val delete = !selected
                    if (delete && !connection.deleteSurroundingText(before.length, 0)) return voice("当前应用不支持替换")
                    if (!connection.commitText(result, 1)) {
                        if (delete) connection.commitText(before, 1)
                        return voice("当前应用不支持插入")
                    }
                    resetComposingTracking()
                } finally {
                    connection.endBatchEdit()
                }
            } else {
                resetComposingTracking()
            }
            val rawOriginal = polishRawSource.ifEmpty { before }
            val offer = createTextPolishRevertOffer(
                finalText = result,
                rawText = rawOriginal,
                aiModel = voiceQueue.aiModel,
                nowMs = now,
                connectionToken = System.identityHashCode(connection)
            )
            val appliedStyle = pendingPolishStyle
            returnToTyping()
            if (offer != null) {
                voiceRevertOffer = offer
                lastRevertPolishStyle = appliedStyle
                main.removeCallbacks(voiceRevertExpiryRunnable)
                main.postDelayed(voiceRevertExpiryRunnable, VoiceRevertPolicy.TTL_MS)
                refreshTopStrip()
            }
            return
        }

        val now = SystemClock.uptimeMillis()
        selfComposingUntilMs = now + SELF_COMPOSING_GUARD_MS
        val committed = runCatching { connection.commitText(result, 1) }.getOrDefault(false)
        if (!committed) return voice("当前应用不支持插入，可点击复制")
        val offer = VoiceRevertPolicy.create(
            finalText = result,
            rawText = voiceQueue.rawText,
            aiModel = voiceQueue.aiModel,
            polished = voiceQueue.polished,
            nowMs = now,
            connectionToken = System.identityHashCode(connection)
        )
        resetComposingTracking()
        returnToTyping()
        if (offer != null) {
            voiceRevertOffer = offer
            lastRevertPolishStyle = PolishStyle.NATURAL
            main.removeCallbacks(voiceRevertExpiryRunnable)
            main.postDelayed(voiceRevertExpiryRunnable, VoiceRevertPolicy.TTL_MS)
            refreshTopStrip()
        }
    }
}
