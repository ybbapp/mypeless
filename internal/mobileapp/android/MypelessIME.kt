package dev.mygo

import android.Manifest
import android.annotation.TargetApi
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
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
import android.view.View
import android.view.ViewGroup
import android.view.WindowInsetsController
import android.view.WindowManager
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.ExtractedTextRequest
import android.view.inputmethod.InlineSuggestionsRequest
import android.view.inputmethod.InlineSuggestionsResponse
import android.view.inputmethod.InputConnection
import android.view.inputmethod.InputMethodManager
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import java.util.concurrent.Executors
import kotlin.concurrent.thread

class MypelessIME : InputMethodService() {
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
    private val probes = Executors.newFixedThreadPool(8)
    private val contextAssocWorker = Executors.newSingleThreadExecutor()
    private val lexiconWorker = Executors.newSingleThreadExecutor()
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

    private lateinit var keyboard: IMEKeyboard
    private lateinit var preview: TextView
    private lateinit var scroll: ScrollView

    private var choice = ""
    private var routes = listOf<ComputeRoute>()
    private var online = listOf<ComputeRoute>()
    private var pending = 0
    @Volatile private var scan = 0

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
    private var busy = false
    private var listening = false
    private var permissionNeeded = false
    private var result = ""
    private var source: InputConnection? = null
    private var before = ""
    private var replace = false
    private var selected = false
    private var activeRoute: ComputeRoute? = null

    // Current input field classification (recomputed per EditorInfo, never mutating preferChinese)
    private var currentProfile: InputFieldProfile = InputFieldProfile.classify(0)

    // Inline composing text tracking & onUpdateSelection self-edit protection
    private var composingActive = false
    private var lastComposingText = ""
    private var composingConnection: InputConnection? = null
    private var selfComposingUntilMs = 0L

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
        lexiconWorker.execute { ensureUserLexiconOnBackground() }
        input.session.onTransformCandidates = { raw, candidates, previous, gen, secure ->
            if (secure) {
                candidates
            } else {
                val boosted = userLexicon?.let { store ->
                    UserLexiconBridge.apply(store, raw, candidates, gen, secure = false)
                } ?: candidates
                candidateBoostHook?.invoke(raw, boosted, previous) ?: boosted
            }
        }
        input.session.onExtraAssociations = { prev, limit, secure ->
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

    private fun ensureKeyboardUpToDate() {
        val desiredPreset = readKeyboardHeightPreset()
        val currentDark = (resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES
        val currentLandscape = resources.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE
        if (!::keyboard.isInitialized ||
            keyboard.heightPreset != desiredPreset ||
            keyboard.dark != currentDark ||
            keyboard.landscape != currentLandscape
        ) {
            if (::keyboard.isInitialized) {
                keyboard.cleanup()
            }
            keyboard = IMEKeyboard(this, desiredPreset)
            setInputView(keyboard)
        }
    }

    private fun syncImeWindowSystemBars() {
        val win = window?.window ?: return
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
        runCatching {
            win.addFlags(WindowManager.LayoutParams.FLAG_DRAWS_SYSTEM_BAR_BACKGROUNDS)
            @Suppress("DEPRECATION")
            win.clearFlags(WindowManager.LayoutParams.FLAG_TRANSLUCENT_NAVIGATION)
            @Suppress("DEPRECATION")
            win.navigationBarColor = navColor
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                win.navigationBarDividerColor = Color.TRANSPARENT
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                win.isNavigationBarContrastEnforced = false
            }
            val decor = win.decorView
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                val appearance = if (dark) 0 else WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS
                win.insetsController?.setSystemBarsAppearance(
                    appearance,
                    WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS
                )
            } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                @Suppress("DEPRECATION")
                var flags = decor.systemUiVisibility
                @Suppress("DEPRECATION")
                flags = if (dark) {
                    flags and View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR.inv()
                } else {
                    flags or View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR
                }
                @Suppress("DEPRECATION")
                decor.systemUiVisibility = flags
            }
        }
    }

    override fun onCreateInputView(): View {
        if (::keyboard.isInitialized) {
            keyboard.cleanup()
        }
        keyboard = IMEKeyboard(this, readKeyboardHeightPreset())
        syncImeWindowSystemBars()
        return keyboard
    }

    override fun onWindowShown() {
        super.onWindowShown()
        syncImeWindowSystemBars()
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
        resetComposingTracking()
        clearContextAssociations(clearDismissed = true)
        clearSession()
        inlineSessionId++
        clearInlineSuggestions(refresh = false)
        currentProfile = InputFieldProfile.classify(info.inputType)
        if (currentProfile.secure) {
            clearSensitiveClipCache()
        }
        input.start(info, currentProfile)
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
        val matchesActiveComposing = composingActive &&
            newSelStart == newSelEnd &&
            candidatesStart >= 0 &&
            candidatesEnd == newSelEnd &&
            (candidatesEnd - candidatesStart) == lastComposingText.length
        val isSelfComposingGuard = composingActive &&
            newSelStart == newSelEnd &&
            (now <= selfComposingUntilMs || matchesActiveComposing)

        if (!isSelfComposingGuard) {
            if (composingActive) {
                // External tap / cursor reposition after self-edit window:
                // reset local tracking and composing session without deleting host text.
                resetComposingTracking()
                input.cancel(erase = false)
            }
            input.selection(newSelStart, newSelEnd, candidatesStart, candidatesEnd)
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
        clearInlineSuggestions(refresh = false)
        clearComposingText(erase = true)
        input.finish()
        clearSession()
        super.onFinishInput()
    }

    override fun onStartInputView(info: EditorInfo, restarting: Boolean) {
        super.onStartInputView(info, restarting)
        ensureKeyboardUpToDate()
        syncImeWindowSystemBars()
        candidateExpanded = false
        drawerVisible = false
        drawerSubPage = DrawerSubPage.GRID
        voiceVisible = false
        currentProfile = InputFieldProfile.classify(info.inputType)
        oneHandedMode = OneHandedMode.fromPref(prefs.getString("oneHandedMode", null))
        if (restarting || inlineViewsSessionId != inlineSessionId) {
            clearInlineSuggestions(refresh = false)
        }
        keyboard.reset(info, currentProfile, oneHandedMode)
        keyboard.setSecureCollapsed(
            IMELayoutSpec.shouldCollapseTopStrip(input.session.secure, inlineViews.isNotEmpty())
        )
        choice = prefs.getString("keyboardChoice", "").orEmpty()
        if (input.session.secure) {
            clearSensitiveClipCache()
        } else {
            inspectClipboardForPrompt()
        }
        discover()
        returnToTyping()
        refreshContextAssociations()
    }

    override fun onFinishInputView(finishingInput: Boolean) {
        scan++
        clearInlineSuggestions(refresh = false)
        clearComposingText(erase = true)
        input.cancel()
        clearSession()
        candidateExpanded = false
        drawerVisible = false
        voiceVisible = false
        if (::keyboard.isInitialized) keyboard.stopAllRepeats()
        super.onFinishInputView(finishingInput)
    }

    override fun onDestroy() {
        scan++
        clearInlineSuggestions(refresh = false)
        runCatching { clipboard?.removePrimaryClipChangedListener(clipListener) }
        clearSensitiveClipCache()
        clearSession()
        input.destroy()
        contextAssocTask?.cancel(true)
        contextAssocWorker.shutdownNow()
        lexiconWorker.shutdown()
        probes.shutdownNow()
        super.onDestroy()
    }

    private fun clearSession() {
        generation++
        recording?.cancel()
        recording = null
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

    private fun discover() {
        val ticket = ++scan
        routes = readIMEConfig(this)?.let(::computeRoutes).orEmpty()
        if (routes.none { it.id == choice }) choice = ""
        online = emptyList()
        pending = routes.size
        for (route in routes) {
            probes.execute {
                if (ticket != scan) return@execute
                val ok = runCatching { route.discover() }.isSuccess
                main.post {
                    if (ticket != scan) return@post
                    pending--
                    if (ok) online = (online + route).sortedBy { it.latency }.distinctBy { it.id }
                    if (::keyboard.isInitialized) {
                        if (drawerVisible) renderDrawer()
                        refreshTopStrip()
                    }
                }
            }
        }
    }

    private fun target() = online.firstOrNull { choice.isEmpty() || it.id == choice }

    private fun hostShortTitle(): String {
        val route = activeRoute ?: target()
        val name = routes.firstOrNull { it.id == choice }?.name
        return when {
            route != null -> route.name + " ▾"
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
            routes.isEmpty() -> "未配对电脑"
            pending > 0 -> "探测电脑中…"
            else -> "${name ?: "电脑"} · 离线"
        }
    }

    private fun hostStatusColor(): Int = with(keyboard) {
        when {
            activeRoute != null || target() != null -> statusOnline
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
            keyboard.topStrip.showTrackpad()
        } else {
            refreshContextAssociations()
            refreshTopStrip()
        }
    }

    internal fun moveCursorByDpad(dir: Int): Boolean {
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

    internal fun onUserTypingKey() {
        if (!input.session.composing) {
            preComposeContextTail = lastContextAssocTail.ifEmpty {
                if (!input.session.secure) {
                    PinyinDecoder.extractHanTail(
                        runCatching { currentInputConnection?.getTextBeforeCursor(16, 0) }.getOrNull(),
                        maxChars = 4
                    )
                } else {
                    ""
                }
            }
        }
        clearContextAssociations(clearDismissed = true)
        if (clipPromptLabel != null) {
            dismissQuickClipboard()
        }
    }

    internal fun onCandidatePicked(item: Candidate) {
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
        renderDrawer()
        refreshTopStrip()
    }

    private fun openDrawer(subPage: DrawerSubPage = DrawerSubPage.GRID) {
        candidateExpanded = false
        voiceVisible = false
        drawerVisible = true
        drawerSubPage = subPage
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

    internal fun returnToTyping() {
        if (input.session.voice) input.cancel()
        clearSession()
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
        submit(polish = false)
    }

    internal fun triggerPolish() {
        submit(polish = true)
    }

    private fun canShowInlinePolish(): Boolean {
        if (input.session.secure || busy) return false
        if (activeRoute == null && target() == null) return false
        val ic = currentInputConnection ?: return false
        val sel = runCatching { ic.getSelectedText(0) }.getOrNull()
        if (!sel.isNullOrBlank()) return true
        val prev = runCatching { ic.getTextBeforeCursor(64, 0) }.getOrNull()
        return !prev.isNullOrBlank()
    }

    private fun resetComposingTracking() {
        composingActive = false
        lastComposingText = ""
        composingConnection = null
        selfComposingUntilMs = 0L
    }

    private fun syncComposingText() {
        val session = input.session
        val ic = currentInputConnection
        if (session.composing && !session.secure && !voiceVisible && !input.isBarOnly && ic != null) {
            val preedit = session.preview
            if (preedit.isEmpty()) {
                clearComposingText(erase = true)
                return
            }
            if (!composingActive || lastComposingText != preedit || composingConnection !== ic) {
                selfComposingUntilMs = SystemClock.uptimeMillis() + SELF_COMPOSING_GUARD_MS
                val applied = runCatching { ic.setComposingText(preedit, 1) }.getOrDefault(false)
                if (applied) {
                    composingActive = true
                    lastComposingText = preedit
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
            composingConnection = null
        }
    }

    private fun clearComposingText(erase: Boolean) {
        if (!composingActive) {
            lastComposingText = ""
            composingConnection = null
            return
        }
        val targetConnection = composingConnection
        composingActive = false
        lastComposingText = ""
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

        // Priority 1: Trackpad
        if (keyboard.isTrackpadActive) {
            keyboard.topStrip.showTrackpad()
            return
        }

        // Priority 2: Voice dictation / AI polish
        if (voiceVisible) {
            val dotColor = when {
                listening -> keyboard.danger
                busy -> keyboard.accentText
                result.isNotEmpty() -> keyboard.statusOnline
                else -> keyboard.statusOffline
            }
            keyboard.topStrip.showVoice(
                statusText = voiceStatusText.ifEmpty { "语音输入" },
                dotColor = dotColor,
                listening = listening,
                hostTitle = hostShortTitle(),
                onStop = { stop() },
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
            keyboard.topStrip.showCandidates(
                items = displayedChoices,
                composing = true,
                previewText = session.preview,
                barOnly = input.isBarOnly && !composingActive,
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

        // Priority 5 & 6: Clipboard quick-paste capsule OR minimal idle toolbar
        keyboard.topStrip.showIdle(
            statusDotColor = hostStatusColor(),
            clipLabel = clipPromptLabel,
            clipExtractedUrl = clipPromptExtractedUrl,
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
            panelButton(controls, "自动 · 局域网优先", weight = 2.1f, highlighted = choice.isEmpty()) {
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

    // ---- Voice dictation & AI polish panel (occupies fixed bodyHeight, zero jump) ----

    private fun showVoicePreviewText(text: String) {
        if (!::preview.isInitialized) return
        preview.text = text
        preview.setTextColor(if (text == "请说话…") keyboard.secondaryInk else keyboard.ink)
        val view = scroll
        view.post { view.fullScroll(View.FOCUS_DOWN) }
    }

    private fun voice(message: String, text: String = result) {
        drawerVisible = false
        candidateExpanded = false
        voiceVisible = true
        voiceStatusText = message
        keyboard.setBodyMode(BodyMode.VOICE)
        refreshTopStrip()
        with(keyboard) {
            voicePanel.removeAllViews()
            preview = label("").apply {
                gravity = Gravity.START
                textSize = 15.5f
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
            showVoicePreviewText(text)
            val buttons = LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
            }
            voicePanel.addView(buttons, LinearLayout.LayoutParams(-1, dp(if (landscape) 40 else 48)))
            panelButton(buttons, "放弃") { returnToTyping() }
            when {
                permissionNeeded -> panelButton(buttons, "麦克风设置", 2f, highlighted = true) {
                    val intent = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName"))
                    runCatching { startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
                        .onFailure { voice("请打开系统设置 → 应用 → Mypeless → 权限") }
                }
                listening -> panelButton(buttons, "停止录音", 2f, dangerTone = true) { stop() }
                busy -> panelButton(buttons, "处理中…", 2f) {}.apply {
                    isEnabled = false
                    alpha = 0.45f
                }
                result.isNotEmpty() -> panelButton(buttons, if (replace) "替换原文" else "插入", 2f, highlighted = true) { insert() }
                else -> panelButton(buttons, "选择电脑", 2f, highlighted = true) { openDrawer(DrawerSubPage.HOSTS) }
            }
        }
    }

    private fun stop() {
        listening = false
        recording?.stop()
        voice("正在识别…", if (::preview.isInitialized) preview.text.toString() else result)
    }

    private fun password(info: EditorInfo): Boolean =
        InputFieldProfile.classify(info.inputType).secure

    private fun submit(polish: Boolean) {
        if (busy) return
        input.voice { startVoice(polish) }
    }

    private fun startVoice(polish: Boolean) {
        if (busy) return
        val editor = currentInputEditorInfo ?: return
        if (password(editor)) return voice("密码框不支持远程输入")
        val connection = currentInputConnection ?: return
        val route = activeRoute ?: target() ?: return voice("请先选择在线电脑")
        if (result.isEmpty()) {
            source = connection
            val selection = connection.getSelectedText(0)?.toString().orEmpty()
            selected = selection.isNotEmpty()
            before = if (selected) selection else connection.getTextBeforeCursor(2048, 0)?.toString().orEmpty()
            replace = polish || selected
            if (polish && before.isBlank()) return voice("请选中文字或把光标放在文字末尾")
        }
        val inputText = result.ifEmpty { before }
        val ticket = ++generation
        fun update(block: () -> Unit) {
            main.post { if (generation == ticket) block() }
        }
        activeRoute = route
        busy = true
        permissionNeeded = false
        voice(if (polish) "正在润色…" else "正在连接麦克风…", if (polish) inputText else "")
        val phone = mypelessDeviceName(this)
        val app = editor.packageName.orEmpty()
        val delta: (String) -> Unit = { partial -> update { showVoicePreviewText(partial) } }
        val capture = if (polish) null else IMERecording(
            route,
            app,
            phone,
            checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED,
            started = { shared ->
                update {
                    listening = true
                    voice(if (shared) "共享麦克风 · 录音中" else "手机麦克风 · 录音中", "请说话…")
                }
            },
            preview = { partial -> update { if (listening) showVoicePreviewText(partial) } },
            finishing = { update { if (listening) stop() } },
            delta = delta
        )
        recording = capture
        thread {
            val response = runCatching { capture?.run() ?: route.polish(inputText, app, phone, delta) }
            update {
                recording = null
                busy = false
                listening = false
                val text = response.getOrNull()
                if (!text.isNullOrBlank()) {
                    result = text
                    voice(if (polish) "润色预览" else "转写预览")
                } else {
                    permissionNeeded = response.exceptionOrNull() is SecurityException
                    if (result.isEmpty()) activeRoute = null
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

    private fun insert() {
        val connection = currentInputConnection ?: return
        val selection = connection.getSelectedText(0)?.toString().orEmpty()
        val matches = if (selected) selection == before else selection.isEmpty() &&
            connection.getTextBeforeCursor(2048, 0)?.toString().orEmpty() == before
        if (connection !== source || !matches) return voice("光标或文字已改变，请恢复后重试")
        connection.beginBatchEdit()
        try {
            val delete = replace && !selected
            if (delete && !connection.deleteSurroundingText(before.length, 0)) return voice("当前应用不支持替换")
            if (!connection.commitText(result, 1)) {
                if (delete) connection.commitText(before, 1)
                return voice("当前应用不支持插入")
            }
            resetComposingTracking()
        } finally {
            connection.endBatchEdit()
        }
        returnToTyping()
    }
}
