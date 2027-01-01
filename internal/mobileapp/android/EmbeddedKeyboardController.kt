package dev.mygo

import android.app.Activity
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.content.res.Configuration
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.Drawable
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.text.TextUtils
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.Toast
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import org.json.JSONObject
import java.util.concurrent.Executors

/**
 * Hosts Mypeless's native [IMEKeyboard] directly inside the mobile host [Activity],
 * sharing [SharedPinyinEngine], [PinyinSession], [UserLexiconStore], English suggestions,
 * and [OneHandedMode] preferences with [MypelessIME] without invoking the OS soft keyboard.
 */
internal class EmbeddedKeyboardController(
    private val appContext: Context,
    private val packs: IMEPackStore,
    private val userLexicon: UserLexiconStore
) : IMEKeyboardHost {
    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor()
    private val lexiconQueue = Executors.newSingleThreadExecutor()
    private val aiPredictWorker = Executors.newSingleThreadExecutor { r ->
        Thread(r, "mypeless-embedded-ai-predict").apply { isDaemon = true }
    }
    @Volatile private var directAiRoute: ComputeRoute? = null
    private val aiPredict = AIPredictController(
        scheduler = { delayMs, task ->
            main.postDelayed(task, delayMs)
            val cancel: () -> Unit = { main.removeCallbacks(task) }
            cancel
        },
        fetcher = { request, onResult ->
            val route = directAiRoute?.takeIf { it.aiPredictSupported }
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
    private val engine by lazy { SharedPinyinEngine(appContext, packs) }
    private val imePrefs by lazy { appContext.getSharedPreferences("mypeless_ime_prefs", Context.MODE_PRIVATE) }
    private val clipboard by lazy { appContext.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager }

    private var activeContext: Context = appContext
    override val hostContext: Context get() = activeContext

    private var wrapper: FrameLayout? = null
    private var keyboardView: IMEKeyboard? = null
    private var hostActivity: Activity? = null

    private var visible = false
    private var dark = false
    private var heightPreset = KeyboardHeightPreset.DEFAULT
    private var oneHandedMode = OneHandedMode.NORMAL
    private var secureField = false
    private var mirrorMode = false
    private var contextBefore = ""
    private var directEnglishWord = ""
    private var englishSuggestions: List<Candidate> = emptyList()
    private var englishGen = 0L
    private var candidateExpanded = false
    private var drawerVisible = false
    private var imeInsets = ImeInsets(0, 0, 0)
    private var lastReportedHeightDp = -1.0
    private val touchScreenLoc = IntArray(2)
    private val activeKeyboardPointers: MutableSet<Int> = mutableSetOf()
    private val keyboardPointers = PointerPartition(activeKeyboardPointers)
    private val splitter = TouchSplitter()

    private val decodeLock = Any()
    private data class DecodeJob(
        val generation: Long,
        val raw: String,
        val previous: String,
        val composing: Boolean,
        val secure: Boolean,
        val expanded: Boolean
    )
    private var nextDecodeJob: DecodeJob? = null
    private var decodeRunning = false
    private data class EnglishJob(val ticket: Long, val word: String)
    private var nextEnglishJob: EnglishJob? = null
    private var englishRunning = false

    override val imeSession: PinyinSession = PinyinSession(
        commit = { text ->
            if (!imeSession.chinese) {
                updateDirectEnglishWord(text)
            } else {
                clearEnglishSuggestions(notify = false)
            }
            emitEvent(
                when (text) {
                    " " -> JSONObject().put("action", "space")
                    "\n" -> JSONObject().put("action", "enter")
                    else -> JSONObject().put("action", "commit").put("text", text)
                }
            )
            true
        },
        delete = {
            if (!imeSession.chinese && directEnglishWord.isNotEmpty()) {
                directEnglishWord = directEnglishWord.dropLast(1)
            }
            emitEvent(JSONObject().put("action", "delete"))
        },
        enter = {
            clearEnglishSuggestions(notify = false)
            emitEvent(JSONObject().put("action", "enter"))
        },
        overflow = {
            main.post { Toast.makeText(appContext, "拼音最多 64 键", Toast.LENGTH_SHORT).show() }
        }
    ).apply {
        onCommit = { committed ->
            if (!secureField) {
                lexiconQueue.execute {
                    userLexicon.recordCommit(
                        text = committed.text,
                        pinyin = committed.keys,
                        prevContext = committed.previous,
                        secure = false
                    )
                }
            }
        }
        // UserLexiconBridge boosting & associations run inside drainDecodeLoop on the worker thread
        // so the main thread never contends with UserLexiconStore's disk lock/fsync.
    }

    private fun emitEvent(payload: JSONObject) {
        PluginHost.emit("remoteinput", "builtinKeyboardEvent", payload)
    }

    private fun emitPreedit(text: String, cursor: Int = -1) {
        val resolvedCursor = if (text.isEmpty()) -1 else cursor
        emitEvent(
            JSONObject()
                .put("action", "preedit")
                .put("text", text)
                .put("cursor", resolvedCursor)
        )
    }

    private fun emitMetrics(isVisible: Boolean, contentHeightDp: Double) {
        if (isVisible && kotlin.math.abs(contentHeightDp - lastReportedHeightDp) < 0.25) return
        lastReportedHeightDp = if (isVisible) contentHeightDp else -1.0
        PluginHost.emit(
            "remoteinput",
            "builtinKeyboardMetrics",
            JSONObject().put("visible", isVisible).put("height", if (isVisible) contentHeightDp else 0.0)
        )
    }

    fun dispatchPointers(event: MotionEvent, remote: (MotionEvent) -> Boolean): Boolean {
        val view = wrapper
        val index = event.actionIndex
        val id = event.getPointerId(index)
        val action = event.actionMasked
        if (action == MotionEvent.ACTION_DOWN) keyboardPointers.clear()
        val down = action == MotionEvent.ACTION_DOWN || action == MotionEvent.ACTION_POINTER_DOWN
        if (view != null && visible && view.isShown && (down || activeKeyboardPointers.isNotEmpty())) {
            view.getLocationOnScreen(touchScreenLoc)
            if (down) {
                val x = IMELayoutSpec.computeRawPointerCoord(event.rawX, event.x, event.getX(index)) - touchScreenLoc[0]
                val y = IMELayoutSpec.computeRawPointerCoord(event.rawY, event.y, event.getY(index)) - touchScreenLoc[1]
                keyboardPointers.begin(id, x >= 0 && x < view.width && y >= 0 && y < view.height)
            }
        }
        if (activeKeyboardPointers.isEmpty()) return remote(event)
        try {
            splitter.dispatch(event, keyboardPointers, true) { part ->
                if (view != null && view.isShown) {
                    val dx = part.rawX - part.x - touchScreenLoc[0]
                    val dy = part.rawY - part.y - touchScreenLoc[1]
                    part.offsetLocation(dx, dy)
                    try {
                        view.dispatchTouchEvent(part)
                    } finally {
                        part.offsetLocation(-dx, -dy)
                    }
                }
            }
            splitter.dispatch(event, keyboardPointers, false) { remote(it) }
            return true
        } finally {
            when (action) {
                MotionEvent.ACTION_POINTER_UP -> keyboardPointers.end(id)
                MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> keyboardPointers.clear()
            }
        }
    }

    fun show(args: JSONObject) {
        main.post { showOnMain(args) }
    }

    fun update(args: JSONObject) {
        main.post { updateOnMain(args) }
    }

    fun hide() {
        main.post { hideOnMain() }
    }

    private fun applyArgs(args: JSONObject) {
        if (args.has("dark")) dark = args.optBoolean("dark", dark)
        if (args.has("heightPreset")) {
            heightPreset = KeyboardHeightPreset.fromPref(args.optString("heightPreset"))
        }
        if (args.has("secure")) secureField = args.optBoolean("secure", secureField)
        if (args.has("mirrorMode")) mirrorMode = args.optBoolean("mirrorMode", mirrorMode)
        if (args.has("contextBefore")) contextBefore = args.optString("contextBefore", "")
    }

    private fun themedContext(activity: Activity): Context {
        val cfg = Configuration(activity.resources.configuration)
        val nightMask = if (dark) Configuration.UI_MODE_NIGHT_YES else Configuration.UI_MODE_NIGHT_NO
        cfg.uiMode = (cfg.uiMode and Configuration.UI_MODE_NIGHT_MASK.inv()) or nightMask
        return activity.createConfigurationContext(cfg)
    }

    private fun ensureMounted(activity: Activity, forceRebuild: Boolean = false) {
        val content = activity.findViewById<ViewGroup>(android.R.id.content) ?: return
        val existingWrapper = wrapper
        val existingKb = keyboardView
        val needsRebuild = forceRebuild ||
            existingWrapper == null ||
            existingKb == null ||
            hostActivity !== activity ||
            existingWrapper.parent !== content ||
            existingKb.dark != dark ||
            existingKb.heightPreset != heightPreset

        if (!needsRebuild) return

        existingWrapper?.let { (it.parent as? ViewGroup)?.removeView(it) }

        activeContext = themedContext(activity)
        val kb = IMEKeyboard(this, heightPreset).apply {
            topStrip.embeddedMode = true
            topStrip.candidateBar.onPreeditCursorTap = { displayOffset ->
                onPreeditCursorTap(displayOffset)
            }
        }
        val density = activeContext.resources.displayMetrics.density.coerceAtLeast(1f)
        val topSwipeZonePx = 28f * density
        val swipeDismissMinPx = 36f * density
        val container = object : FrameLayout(activeContext) {
            private var swipeTracking = false
            private var swipeStartX = 0f
            private var swipeStartY = 0f

            override fun onInterceptTouchEvent(ev: MotionEvent): Boolean {
                when (ev.actionMasked) {
                    MotionEvent.ACTION_DOWN -> {
                        swipeTracking = ev.y <= topSwipeZonePx
                        swipeStartX = ev.x
                        swipeStartY = ev.y
                    }
                    MotionEvent.ACTION_POINTER_DOWN -> swipeTracking = false
                    MotionEvent.ACTION_MOVE -> {
                        if (swipeTracking && ev.pointerCount == 1) {
                            val dy = ev.y - swipeStartY
                            val dx = kotlin.math.abs(ev.x - swipeStartX)
                            if (dy >= swipeDismissMinPx && dy > dx * 1.3f) {
                                swipeTracking = false
                                emitEvent(JSONObject().put("action", "hide"))
                                return true
                            }
                        } else {
                            swipeTracking = false
                        }
                    }
                    MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                        swipeTracking = false
                    }
                }
                return super.onInterceptTouchEvent(ev)
            }
        }.apply {
            setBackgroundColor(kb.canvasBg)
            isClickable = true
            isFocusable = false
            addView(
                kb,
                FrameLayout.LayoutParams(
                    ViewGroup.LayoutParams.MATCH_PARENT,
                    kb.currentHeightPx,
                    Gravity.TOP
                )
            )
        }
        fun readInsets(insets: WindowInsetsCompat?): ImeInsets {
            if (insets == null) return ImeInsets(0, 0, 0)
            val nav = insets.getInsets(WindowInsetsCompat.Type.navigationBars())
            val cutout = insets.getInsets(WindowInsetsCompat.Type.displayCutout())
            return IMELayoutSpec.resolveImeInsets(
                navLeftPx = nav.left,
                navRightPx = nav.right,
                navBottomPx = nav.bottom,
                cutoutLeftPx = cutout.left,
                cutoutRightPx = cutout.right,
                cutoutBottomPx = cutout.bottom
            )
        }
        ViewCompat.setOnApplyWindowInsetsListener(container) { v, insets ->
            val next = readInsets(insets)
            if (next != imeInsets) {
                imeInsets = next
                v.setPadding(imeInsets.left, 0, imeInsets.right, imeInsets.bottom)
                updateContainerLayout()
            }
            insets
        }
        imeInsets = readInsets(ViewCompat.getRootWindowInsets(content))
        container.setPadding(imeInsets.left, 0, imeInsets.right, imeInsets.bottom)

        val lp = FrameLayout.LayoutParams(
            ViewGroup.LayoutParams.MATCH_PARENT,
            kb.currentHeightPx + imeInsets.bottom,
            Gravity.BOTTOM
        )
        content.addView(container, lp)
        ViewCompat.requestApplyInsets(container)
        hostActivity = activity
        wrapper = container
        keyboardView = kb
    }

    private fun updateContainerLayout() {
        val container = wrapper ?: return
        val kb = keyboardView ?: return
        val kbLp = kb.layoutParams as? FrameLayout.LayoutParams
        if (kbLp != null && kbLp.height != kb.currentHeightPx) {
            kbLp.height = kb.currentHeightPx
            kb.layoutParams = kbLp
        }
        val lp = container.layoutParams as? FrameLayout.LayoutParams
        val totalPx = kb.currentHeightPx + imeInsets.bottom
        if (lp != null && lp.height != totalPx) {
            lp.height = totalPx
            container.layoutParams = lp
        }
        if (visible) {
            val density = activeContext.resources.displayMetrics.density.coerceAtLeast(1f)
            emitMetrics(true, kb.currentHeightPx.toDouble() / density.toDouble())
        }
    }

    private fun showOnMain(args: JSONObject) {
        applyArgs(args)
        val activity = PluginHost.activity ?: return
        val wasVisible = visible
        oneHandedMode = OneHandedMode.fromPref(imePrefs.getString("oneHandedMode", null))
        ensureMounted(activity)
        val kb = keyboardView ?: return
        val container = wrapper ?: return

        visible = true
        drawerVisible = false
        if (!wasVisible) {
            candidateExpanded = false
            synchronized(decodeLock) { nextDecodeJob = null }
            clearEnglishSuggestions(notify = false)
            imeSession.reset(password = secureField, zh = !secureField)
            kb.reset(EditorInfo(), InputFieldProfile.classify(0), oneHandedMode)
            emitPreedit("")
        } else if (imeSession.secure != secureField) {
            imeSession.reset(password = secureField, zh = !secureField)
            candidateExpanded = false
            clearEnglishSuggestions(notify = false)
            emitPreedit("")
        }

        kb.setSecureCollapsed(secureField)
        kb.setBodyMode(if (candidateExpanded) BodyMode.CANDIDATE_GRID else BodyMode.TYPING)
        kb.surface.setOneHandedMode(oneHandedMode)
        kb.surface.syncLanguageAndAction()
        container.visibility = View.VISIBLE
        container.bringToFront()
        refreshTopStrip()
        updateContainerLayout()

        val density = activeContext.resources.displayMetrics.density.coerceAtLeast(1f)
        emitMetrics(true, kb.currentHeightPx.toDouble() / density.toDouble())

        worker.execute {
            runCatching {
                engine.invalidatePackCache()
                engine.decoder()
            }
            probeDirectAiRouteAsync()
        }
        IMEBasePackSyncer.triggerSyncIfMissing(appContext) {
            worker.execute {
                runCatching {
                    engine.invalidatePackCache()
                    engine.decoder()
                }
            }
        }
    }

    private fun updateOnMain(args: JSONObject) {
        applyArgs(args)
        if (!visible) return
        val activity = PluginHost.activity ?: return
        ensureMounted(activity)
        val kb = keyboardView ?: return
        if (imeSession.secure != secureField) {
            imeSession.reset(password = secureField, zh = !secureField)
            candidateExpanded = false
            drawerVisible = false
            clearEnglishSuggestions(notify = false)
            emitPreedit("")
        }
        if (secureField && drawerVisible) {
            drawerVisible = false
        }
        kb.setSecureCollapsed(secureField)
        kb.setBodyMode(
            when {
                drawerVisible && !secureField -> BodyMode.DRAWER
                candidateExpanded && !secureField -> BodyMode.CANDIDATE_GRID
                else -> BodyMode.TYPING
            }
        )
        if (drawerVisible && !secureField) {
            renderDrawer(kb)
        }
        kb.surface.syncLanguageAndAction()
        if (!imeSession.chinese && !secureField) {
            scheduleEnglishSuggestions()
        }
        refreshTopStrip()
        updateContainerLayout()
    }

    private fun flushUserLexiconAsync() {
        if (!lexiconQueue.isShutdown) {
            runCatching { lexiconQueue.execute { runCatching { userLexicon.flush() } } }
        }
    }

    private fun hideOnMain() {
        aiPredict.clearCache()
        synchronized(decodeLock) { nextDecodeJob = null }
        clearEnglishSuggestions(notify = false)
        candidateExpanded = false
        drawerVisible = false
        imeSession.reset(password = secureField, zh = imeSession.chinese)
        emitPreedit("")
        flushUserLexiconAsync()
        keyboardView?.setBodyMode(BodyMode.TYPING)
        if (!visible && wrapper?.visibility != View.VISIBLE) return
        visible = false
        keyboardView?.surface?.cancelActiveTouches()
        keyboardView?.candidateGrid?.stopDeleteRepeat()
        wrapper?.visibility = View.GONE
        emitMetrics(false, 0.0)
    }

    private fun updateDirectEnglishWord(text: String) {
        if (mirrorMode) {
            directEnglishWord = ""
            return
        }
        for (c in text) {
            if (c in 'a'..'z' || c in 'A'..'Z') {
                directEnglishWord = (directEnglishWord + c).takeLast(32)
            } else {
                directEnglishWord = ""
            }
        }
    }

    private fun activeEnglishWord(): String {
        if (imeSession.chinese || secureField) return ""
        return if (mirrorMode) SharedPinyinEngine.extractEnglishWord(contextBefore) else directEnglishWord
    }

    private fun clearEnglishSuggestions(notify: Boolean) {
        synchronized(decodeLock) { nextEnglishJob = null }
        englishGen++
        directEnglishWord = ""
        if (englishSuggestions.isNotEmpty()) {
            englishSuggestions = emptyList()
            if (notify) refreshTopStrip()
        }
    }

    private fun scheduleEnglishSuggestions() {
        val word = activeEnglishWord()
        if (word.length < 2) {
            synchronized(decodeLock) { nextEnglishJob = null }
            englishGen++
            if (englishSuggestions.isNotEmpty()) {
                englishSuggestions = emptyList()
                refreshTopStrip()
            }
            return
        }
        val ticket = ++englishGen
        val job = EnglishJob(ticket, word)
        val shouldStart: Boolean
        synchronized(decodeLock) {
            nextEnglishJob = job
            shouldStart = !englishRunning
            if (shouldStart) englishRunning = true
        }
        if (shouldStart) {
            worker.execute(::drainEnglishLoop)
        }
    }

    private fun drainEnglishLoop() {
        while (true) {
            val job = synchronized(decodeLock) {
                val next = nextEnglishJob
                nextEnglishJob = null
                if (next == null) {
                    englishRunning = false
                }
                next
            } ?: return
            val results = runCatching { engine.decoder().decodeEnglish(job.word, job.ticket, limit = 8) }.getOrDefault(emptyList())
            val superseded = synchronized(decodeLock) { nextEnglishJob != null }
            if (superseded) continue
            main.post {
                if (!visible || job.ticket != englishGen || imeSession.chinese || secureField) return@post
                englishSuggestions = results
                refreshTopStrip()
            }
        }
    }

    private fun scheduleDecode(expanded: Boolean = candidateExpanded) {
        val generation = imeSession.generation
        val raw = imeSession.raw
        val previous = imeSession.previous
        val composing = imeSession.composing
        val chinese = imeSession.chinese
        val secure = secureField
        if (!chinese || secure || (!composing && previous.isEmpty())) {
            synchronized(decodeLock) { nextDecodeJob = null }
            return
        }
        val job = DecodeJob(generation, raw, previous, composing, secure, expanded)
        val shouldStart: Boolean
        synchronized(decodeLock) {
            nextDecodeJob = job
            shouldStart = !decodeRunning
            if (shouldStart) decodeRunning = true
        }
        if (shouldStart) {
            worker.execute(::drainDecodeLoop)
        }
    }

    private fun drainDecodeLoop() {
        while (true) {
            val job = synchronized(decodeLock) {
                val next = nextDecodeJob
                nextDecodeJob = null
                if (next == null) {
                    decodeRunning = false
                }
                next
            } ?: return
            val limit = if (job.expanded) PinyinInput.EXPANDED_LIMIT else PinyinInput.NORMAL_LIMIT
            val results = runCatching {
                val decoder = engine.decoder()
                if (job.composing && job.raw.isNotEmpty()) {
                    val decoded = decoder.decode(job.raw, job.generation, job.previous, limit)
                    UserLexiconBridge.apply(userLexicon, job.raw, decoded, job.generation, job.secure)
                } else {
                    val extra = if (job.secure) emptyList() else userLexicon.associations(job.previous, 6)
                    val base = decoder.nextForContext(job.previous, job.generation, extra, minOf(limit, 24))
                    UserLexiconBridge.mergeAssociations(extra, base, job.generation, minOf(limit, 24))
                }
            }.getOrDefault(emptyList())
            val superseded = synchronized(decodeLock) { nextDecodeJob != null }
            if (superseded) continue
            main.post {
                if (!visible) return@post
                imeSession.acceptPrepared(job.generation, results)
                refreshTopStrip()
                scheduleOrCancelAIPredict()
            }
        }
    }

    private fun probeDirectAiRouteAsync() {
        val snap = readIMEConfigSnapshot(appContext) ?: run {
            directAiRoute = null
            return
        }
        val ranked = rankComputeRoutes(snap.routes, "", snap.activeHostID)
        for (route in ranked.take(2)) {
            if (runCatching { route.discover() }.isSuccess) {
                directAiRoute = route
                return
            }
        }
    }

    private fun scheduleOrCancelAIPredict() {
        if (!visible) {
            aiPredict.cancel()
            return
        }
        if (secureField) {
            aiPredict.clearCache()
            return
        }
        val kb = keyboardView ?: return
        if (imeSession.stale) {
            aiPredict.cancel()
            return
        }
        val aiEnabled = imePrefs.getBoolean("aiCandidateEnabled", true)
        val backendAvailable = directAiRoute?.aiPredictSupported == true || HostComputeBridge.isProxyReady()
        aiPredict.onStateChanged(
            enabled = aiEnabled,
            effectiveChinese = imeSession.chinese,
            composing = imeSession.composing,
            secure = secureField,
            voice = imeSession.voice,
            drawerOpen = drawerVisible,
            candidateExpanded = candidateExpanded,
            trackpadActive = kb.isTrackpadActive,
            isCursorAtEnd = imeSession.isCursorAtEnd,
            generation = imeSession.generation,
            rawPinyin = imeSession.raw,
            selectedPrefix = imeSession.selectedText,
            topLocal = imeSession.allChoices.filterNot { it.isAI }.take(3).map { it.text },
            contextBefore = imeTextBeforeCursor(40),
            backendAvailable = backendAvailable,
            onSuggestionReady = { gen, raw, aiText ->
                val activeKb = keyboardView ?: return@onStateChanged
                if (
                    !visible ||
                    secureField ||
                    drawerVisible ||
                    candidateExpanded ||
                    activeKb.isTrackpadActive ||
                    !activeKb.topStrip.candidateBar.canAcceptAIInjection()
                ) {
                    return@onStateChanged
                }
                if (imeSession.injectAICandidate(gen, raw, aiText)) {
                    refreshTopStrip()
                }
            }
        )
    }

    private fun afterSessionMutation() {
        aiPredict.cancel()
        if (imeSession.composing) {
            emitPreedit(imeSession.preview, imeSession.fullDisplayCursorOffset())
        } else {
            emitPreedit("")
        }
        if (!imeSession.composing && candidateExpanded && imeSession.allChoices.isEmpty()) {
            candidateExpanded = false
            keyboardView?.setBodyMode(BodyMode.TYPING)
        }
        keyboardView?.surface?.syncLanguageAndAction()
        if (imeSession.chinese && !secureField) {
            clearEnglishSuggestions(notify = false)
            refreshTopStrip()
            if (imeSession.composing || imeSession.previous.isNotEmpty()) {
                scheduleDecode(candidateExpanded)
            } else {
                synchronized(decodeLock) { nextDecodeJob = null }
            }
        } else {
            synchronized(decodeLock) { nextDecodeJob = null }
            scheduleEnglishSuggestions()
            refreshTopStrip()
        }
    }

    // MARK: - IMEKeyboardHost implementation

    override fun imeTextBeforeCursor(maxChars: Int): String {
        val src = if (mirrorMode) contextBefore else directEnglishWord
        if (src.isEmpty()) return ""
        return if (src.length <= maxChars) src else src.takeLast(maxChars)
    }

    override fun imeType(text: String) {
        imeSession.type(text)
        afterSessionMutation()
    }

    override fun imeCommitDirect(text: String) {
        if (imeSession.composing) {
            imeSession.settle()
        }
        updateDirectEnglishWord(text)
        emitEvent(JSONObject().put("action", "commit").put("text", text))
        afterSessionMutation()
    }

    override fun imeReplaceTrailingSpaceWithPeriod(): Boolean {
        clearEnglishSuggestions(notify = false)
        emitEvent(JSONObject().put("action", "delete"))
        emitEvent(JSONObject().put("action", "commit").put("text", ". "))
        return true
    }

    override fun imeBackspace() {
        imeSession.backspace()
        afterSessionMutation()
    }

    override fun imeReturnKey() {
        imeSession.returnKey()
        afterSessionMutation()
    }

    override fun imeToggleLanguage(onAfter: () -> Unit) {
        imeSession.toggle()
        clearEnglishSuggestions(notify = false)
        onAfter()
        afterSessionMutation()
    }

    override fun imeSettle(onAfter: () -> Unit) {
        if (imeSession.composing) {
            imeSession.settle()
        }
        onAfter()
        afterSessionMutation()
    }

    override fun imeApplyEnglishSuggestion(item: Candidate) {
        val word = activeEnglishWord()
        if (word.isEmpty()) return
        repeat(word.length) {
            emitEvent(JSONObject().put("action", "delete"))
        }
        emitEvent(JSONObject().put("action", "commit").put("text", item.text + " "))
        clearEnglishSuggestions(notify = true)
    }

    override fun onCandidatePicked(item: Candidate) {
        aiPredict.cancel()
        if (imeSession.choose(item)) {
            if (!imeSession.composing && candidateExpanded) {
                candidateExpanded = false
                keyboardView?.setBodyMode(BodyMode.TYPING)
            }
            afterSessionMutation()
        }
    }

    override fun setCandidateExpanded(expanded: Boolean) {
        val allow = expanded && imeSession.allChoices.isNotEmpty() && !secureField
        if (candidateExpanded == allow && (!allow || !drawerVisible)) return
        if (allow) drawerVisible = false
        candidateExpanded = allow
        keyboardView?.setBodyMode(if (allow) BodyMode.CANDIDATE_GRID else BodyMode.TYPING)
        if (allow) {
            scheduleDecode(expanded = true)
        } else {
            keyboardView?.candidateGrid?.stopDeleteRepeat()
        }
        refreshTopStrip()
    }

    private fun moveComposingCursor(dir: Int): Boolean {
        if (!imeSession.composing) return false
        if (!imeSession.moveCursor(dir)) return false
        emitPreedit(imeSession.preview, imeSession.fullDisplayCursorOffset())
        refreshTopStrip()
        return true
    }

    private fun onPreeditCursorTap(displayOffset: Int) {
        if (!imeSession.composing) return
        val targetRaw = imeSession.rawOffsetForFullDisplay(displayOffset)
        if (imeSession.setCursor(targetRaw)) {
            keyboardView?.let { kb ->
                kb.performKeyHaptic(IMEKeyboard.HapticKind.CHAR, kb)
            }
            emitPreedit(imeSession.preview, imeSession.fullDisplayCursorOffset())
            refreshTopStrip()
        } else {
            keyboardView?.topStrip?.candidateBar?.setPreeditCursorOffset(imeSession.fullDisplayCursorOffset())
        }
    }

    override fun moveCursorByDpad(dir: Int): Boolean {
        if (imeSession.composing) {
            return moveComposingCursor(dir)
        }
        clearEnglishSuggestions(notify = false)
        emitEvent(JSONObject().put("action", "moveCursor").put("delta", dir))
        return true
    }

    override fun showSystemImePicker() {
        emitEvent(JSONObject().put("action", "switchSystem"))
    }

    override fun setOneHandedMode(mode: OneHandedMode) {
        oneHandedMode = mode
        imePrefs.edit().putString("oneHandedMode", mode.prefValue).apply()
        keyboardView?.surface?.setOneHandedMode(mode)
    }

    override fun onTrackpadStateChanged(active: Boolean) {
        refreshTopStrip()
    }

    override fun onDismissSuggestionsOrDrawer() {
        if (drawerVisible) {
            returnToTyping()
            return
        }
        if (candidateExpanded) {
            setCandidateExpanded(false)
            return
        }
        if (!imeSession.chinese && englishSuggestions.isNotEmpty()) {
            clearEnglishSuggestions(notify = true)
            return
        }
        if (!imeSession.composing && imeSession.allChoices.isNotEmpty()) {
            imeSession.reset(password = secureField, zh = imeSession.chinese)
            refreshTopStrip()
        }
    }

    override fun returnToTyping() {
        drawerVisible = false
        candidateExpanded = false
        keyboardView?.candidateGrid?.stopDeleteRepeat()
        keyboardView?.setBodyMode(BodyMode.TYPING)
        refreshTopStrip()
    }

    override fun triggerVoice() {
        if (secureField) return
        drawerVisible = false
        candidateExpanded = false
        keyboardView?.candidateGrid?.stopDeleteRepeat()
        keyboardView?.setBodyMode(BodyMode.TYPING)
        refreshTopStrip()
        emitEvent(JSONObject().put("action", "voiceStart"))
    }

    override fun toggleDrawer() {
        if (secureField) return
        val kb = keyboardView ?: return
        if (drawerVisible) {
            returnToTyping()
            return
        }
        if (candidateExpanded) {
            candidateExpanded = false
            kb.candidateGrid.stopDeleteRepeat()
        }
        drawerVisible = true
        kb.setBodyMode(BodyMode.DRAWER)
        renderDrawer(kb)
        refreshTopStrip()
    }

    private fun inspectDrawerClipboardHasText(): Boolean {
        if (secureField) return false
        val desc = runCatching { clipboard?.primaryClipDescription }.getOrNull() ?: return false
        return (0 until desc.mimeTypeCount).any { idx ->
            val mime = desc.getMimeType(idx)
            mime.startsWith("text/") ||
                mime == ClipDescription.MIMETYPE_TEXT_PLAIN ||
                mime == ClipDescription.MIMETYPE_TEXT_HTML
        }
    }

    private fun pasteClipboardFromDrawer() {
        val text = runCatching {
            val clip = clipboard?.primaryClip ?: return@runCatching null
            if (clip.itemCount <= 0) return@runCatching null
            clip.getItemAt(0)?.coerceToText(activeContext)?.toString()?.take(65536)
        }.getOrNull()
        if (text.isNullOrEmpty()) {
            Toast.makeText(appContext, "剪贴板为空", Toast.LENGTH_SHORT).show()
            return
        }
        returnToTyping()
        emitEvent(JSONObject().put("action", "commit").put("text", text))
    }

    private fun renderDrawer(kb: IMEKeyboard) {
        with(kb) {
            drawerPanel.removeAllViews()
            val gap = dp(if (landscape) 6 else 8)
            val badgeSizePx = dp(if (landscape) 28 else 34)
            val badgeRadiusDp = if (landscape) 8 else 10
            val iconSizeDp = if (landscape) 18 else 20

            fun addToolCard(
                row: LinearLayout,
                title: String,
                subtitle: String,
                icon: Drawable,
                badgeFill: Int,
                badgeBorder: Int = Color.TRANSPARENT,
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
                val iconBadge = FrameLayout(context).apply {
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
                        FrameLayout.LayoutParams(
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
                        typeface = Typeface.DEFAULT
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

            val clipHasContent = inspectDrawerClipboardHasText()
            val oneHandActive = oneHandedMode != OneHandedMode.NORMAL
            val numpadActive = isNumpadPage

            // Row 1: 剪贴板, 单手模式, 数字键盘
            val row1 = LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
            }
            addToolCard(
                row = row1,
                title = "剪贴板",
                subtitle = if (clipHasContent) "点击粘贴" else IMEDrawerSpec.clipboardSubtitle(hasShareLink = false, hasContent = false),
                icon = MypelessClipboardDrawable(
                    baseColor = ink,
                    density = dpf(1f),
                    sizeDp = iconSizeDp
                ),
                badgeFill = tileSlateBg
            ) {
                pasteClipboardFromDrawer()
            }
            addToolCard(
                row = row1,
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
                addStartMargin = true
            ) {
                setOneHandedMode(oneHandedMode.next())
                renderDrawer(kb)
            }
            addToolCard(
                row = row1,
                title = "数字键盘",
                subtitle = IMEDrawerSpec.numpadSubtitle(numpadActive),
                icon = MypelessNumpadDrawable(
                    baseColor = if (numpadActive) accentText else ink,
                    density = dpf(1f),
                    sizeDp = iconSizeDp
                ),
                badgeFill = if (numpadActive) tileBlueBg else tileSlateBg,
                active = numpadActive,
                addStartMargin = true
            ) {
                val wasNumpad = isNumpadPage
                returnToTyping()
                if (wasNumpad) surface.openLetters() else surface.openNumpad()
            }
            drawerPanel.addView(row1, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f))

            // Row 2: 切换输入法, 收起键盘
            val row2 = LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
            }
            addToolCard(
                row = row2,
                title = "切换输入法",
                subtitle = "系统键盘",
                icon = MypelessSwitchIMEDrawable(voiceMintIcon, dpf(1f), iconSizeDp),
                badgeFill = voiceMintBg,
                badgeBorder = voiceMintBorder
            ) {
                returnToTyping()
                emitEvent(JSONObject().put("action", "switchSystem"))
            }
            addToolCard(
                row = row2,
                title = "收起键盘",
                subtitle = "隐藏键盘",
                icon = MypelessHideKeyboardDrawable(ink, dpf(1f), iconSizeDp),
                badgeFill = tileSlateBg,
                addStartMargin = true
            ) {
                returnToTyping()
                emitEvent(JSONObject().put("action", "hide"))
            }
            drawerPanel.addView(row2, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f).apply {
                topMargin = gap
            })
        }
    }

    override fun refreshTopStrip() {
        val kb = keyboardView ?: return
        if (secureField) {
            kb.setSecureCollapsed(true)
            return
        }
        if (drawerVisible) {
            kb.topStrip.showDrawer(
                hostLabel = "键盘工具",
                statusDotColor = kb.statusOffline,
                hostPickerActive = false
            )
            return
        }
        if (kb.isTrackpadActive && !imeSession.composing) {
            kb.topStrip.showTrackpad()
            return
        }
        if (candidateExpanded) {
            kb.topStrip.showExpandedHeader(imeSession.preview)
            kb.candidateGrid.render(
                items = imeSession.allChoices,
                composing = imeSession.composing,
                scrollKey = "${imeSession.raw}|${imeSession.generation}"
            )
            return
        }
        if (!imeSession.chinese && englishSuggestions.isNotEmpty()) {
            kb.topStrip.showCandidates(
                items = englishSuggestions,
                composing = false,
                previewText = "",
                barOnly = false,
                showLeftDrawerBtn = true,
                scrollResetKey = "en|${activeEnglishWord()}|$englishGen",
                isEnglishMode = true,
                allowExpand = false,
                isStale = false
            )
            return
        }
        val items = imeSession.allChoices
        val composing = imeSession.composing
        if (composing || items.isNotEmpty()) {
            kb.topStrip.candidateBar.setPreeditCursorOffset(if (composing) imeSession.fullDisplayCursorOffset() else -1)
            kb.topStrip.showCandidates(
                items = items,
                composing = composing,
                previewText = imeSession.preview,
                barOnly = false,
                showLeftDrawerBtn = !composing,
                scrollResetKey = "${imeSession.raw}|${imeSession.generation}",
                isEnglishMode = false,
                allowExpand = composing && items.size > 4,
                isStale = imeSession.stale
            )
            return
        }
        kb.topStrip.candidateBar.setPreeditCursorOffset(-1)
        kb.topStrip.showIdle(
            statusDotColor = kb.statusOffline,
            clipLabel = null,
            clipExtractedUrl = null,
            syncedClipLabel = null,
            canPolish = false
        )
    }
}

// Android hides MotionEvent.split. Reindex the action for each independent stream,
// preserving the raw-to-window offset for the remote cursor and nested views.
internal class TouchSplitter {
    private val properties = Array(32) { MotionEvent.PointerProperties() }
    private val coords = Array(32) { MotionEvent.PointerCoords() }

    inline fun dispatch(
        event: MotionEvent, pointers: PointerPartition, keyboard: Boolean,
        snap: Set<Int>? = null, maxY: Float = 0f, deliver: (MotionEvent) -> Unit
    ) {
        val action = event.actionMasked
        val down = action == MotionEvent.ACTION_DOWN || action == MotionEvent.ACTION_POINTER_DOWN
        val up = action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_POINTER_UP
        val changed = if (down || up) event.actionIndex else -1
        pointers.route(event.pointerCount, changed, keyboard, event::getPointerId) { count, index ->
            if (count == event.pointerCount && snap.isNullOrEmpty()) {
                deliver(event)
                return
            }
            val dx = event.rawX - event.x
            val dy = event.rawY - event.y
            var out = 0
            for (i in 0 until event.pointerCount) {
                val id = event.getPointerId(i)
                if (!pointers.includes(id, keyboard)) continue
                event.getPointerProperties(i, properties[out])
                val point = coords[out++]
                event.getPointerCoords(i, point)
                if (snap?.contains(id) == true) point.y = minOf(point.y, maxY)
                point.x += dx
                point.y += dy
            }
            val mapped = when {
                down && count == 1 -> MotionEvent.ACTION_DOWN
                up && count == 1 -> MotionEvent.ACTION_UP
                down || up -> action or (index shl MotionEvent.ACTION_POINTER_INDEX_SHIFT)
                else -> action
            }
            val part = MotionEvent.obtain(event.downTime, event.eventTime, mapped, count, properties, coords,
                event.metaState, event.buttonState, event.xPrecision, event.yPrecision, event.deviceId,
                event.edgeFlags, event.source, event.flags)
            try {
                part.offsetLocation(-dx, -dy)
                deliver(part)
            } finally {
                part.recycle()
            }
        }
    }
}
