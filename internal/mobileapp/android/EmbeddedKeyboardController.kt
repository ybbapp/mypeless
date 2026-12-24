package dev.mygo

import android.app.Activity
import android.content.Context
import android.content.res.Configuration
import android.graphics.Rect
import android.os.Handler
import android.os.Looper
import android.view.Gravity
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import android.widget.FrameLayout
import android.widget.Toast
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import org.json.JSONObject
import java.util.concurrent.Executors
import java.util.concurrent.Future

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
    private val engine by lazy { SharedPinyinEngine(appContext, packs) }
    private val imePrefs by lazy { appContext.getSharedPreferences("mypeless_ime_prefs", Context.MODE_PRIVATE) }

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
    private var navBottomPx = 0
    private var lastReportedHeightDp = -1.0

    private var decodeTask: Future<*>? = null
    private var englishTask: Future<*>? = null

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
        onTransformCandidates = { raw, candidates, _, generation, secure ->
            UserLexiconBridge.apply(userLexicon, raw, candidates, generation, secure)
        }
        onExtraAssociations = { previous, limit, secure ->
            if (secure || previous.isEmpty()) emptyList() else userLexicon.associations(previous, limit)
        }
    }

    private fun emitEvent(payload: JSONObject) {
        PluginHost.emit("remoteinput", "builtinKeyboardEvent", payload)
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

    fun ownsTouch(event: MotionEvent): Boolean {
        val view = wrapper ?: return false
        if (!visible || view.visibility != View.VISIBLE) return false
        val rect = Rect()
        if (!view.getGlobalVisibleRect(rect)) return false
        return rect.contains(event.rawX.toInt(), event.rawY.toInt())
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
        val kb = IMEKeyboard(this, heightPreset)
        val container = FrameLayout(activeContext).apply {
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
        ViewCompat.setOnApplyWindowInsetsListener(container) { v, insets ->
            val nav = insets.getInsets(WindowInsetsCompat.Type.navigationBars()).bottom
            if (nav != navBottomPx) {
                navBottomPx = nav
                v.setPadding(0, 0, 0, navBottomPx)
                updateContainerLayout()
            }
            insets
        }
        navBottomPx = ViewCompat.getRootWindowInsets(content)
            ?.getInsets(WindowInsetsCompat.Type.navigationBars())?.bottom ?: 0
        container.setPadding(0, 0, 0, navBottomPx)

        val lp = FrameLayout.LayoutParams(
            ViewGroup.LayoutParams.MATCH_PARENT,
            kb.currentHeightPx + navBottomPx,
            Gravity.BOTTOM
        )
        content.addView(container, lp)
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
        val totalPx = kb.currentHeightPx + navBottomPx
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
        if (!wasVisible) {
            candidateExpanded = false
            decodeTask?.cancel(true)
            decodeTask = null
            clearEnglishSuggestions(notify = false)
            imeSession.reset(password = secureField, zh = !secureField)
            kb.reset(EditorInfo(), InputFieldProfile.classify(0), oneHandedMode)
            emitEvent(JSONObject().put("action", "preedit").put("text", ""))
        } else if (imeSession.secure != secureField) {
            imeSession.reset(password = secureField, zh = !secureField)
            candidateExpanded = false
            clearEnglishSuggestions(notify = false)
            emitEvent(JSONObject().put("action", "preedit").put("text", ""))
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

        worker.execute { runCatching { engine.decoder() } }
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
            clearEnglishSuggestions(notify = false)
            emitEvent(JSONObject().put("action", "preedit").put("text", ""))
        }
        kb.setSecureCollapsed(secureField)
        kb.surface.syncLanguageAndAction()
        if (!imeSession.chinese && !secureField) {
            scheduleEnglishSuggestions()
        }
        refreshTopStrip()
        updateContainerLayout()
    }

    private fun hideOnMain() {
        decodeTask?.cancel(true)
        decodeTask = null
        clearEnglishSuggestions(notify = false)
        candidateExpanded = false
        imeSession.reset(password = secureField, zh = imeSession.chinese)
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
        englishTask?.cancel(true)
        englishTask = null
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
            englishTask?.cancel(true)
            englishTask = null
            englishGen++
            if (englishSuggestions.isNotEmpty()) {
                englishSuggestions = emptyList()
                refreshTopStrip()
            }
            return
        }
        val ticket = ++englishGen
        englishTask?.cancel(true)
        englishTask = worker.submit {
            val results = runCatching { engine.decoder().decodeEnglish(word, ticket, limit = 8) }.getOrDefault(emptyList())
            main.post {
                if (!visible || ticket != englishGen || imeSession.chinese || secureField) return@post
                englishSuggestions = results
                refreshTopStrip()
            }
        }
    }

    private fun scheduleDecode(expanded: Boolean = candidateExpanded) {
        decodeTask?.cancel(true)
        val generation = imeSession.generation
        val raw = imeSession.raw
        val previous = imeSession.previous
        val composing = imeSession.composing
        val chinese = imeSession.chinese
        val secure = secureField
        if (!chinese || secure) return
        val limit = if (expanded) PinyinInput.EXPANDED_LIMIT else PinyinInput.NORMAL_LIMIT
        if (!composing && previous.isEmpty()) return

        decodeTask = worker.submit {
            val results = runCatching {
                val decoder = engine.decoder()
                if (composing && raw.isNotEmpty()) {
                    decoder.decode(raw, generation, previous, limit)
                } else {
                    val extra = userLexicon.associations(previous, 6)
                    decoder.nextForContext(previous, generation, extra, minOf(limit, 24))
                }
            }.getOrDefault(emptyList())

            main.post {
                if (!visible) return@post
                imeSession.accept(generation, results)
                refreshTopStrip()
            }
        }
    }

    private fun afterSessionMutation() {
        val preedit = if (imeSession.composing) imeSession.preview else ""
        emitEvent(JSONObject().put("action", "preedit").put("text", preedit))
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
                decodeTask?.cancel(true)
                decodeTask = null
            }
        } else {
            decodeTask?.cancel(true)
            decodeTask = null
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
        if (candidateExpanded == allow) return
        candidateExpanded = allow
        keyboardView?.setBodyMode(if (allow) BodyMode.CANDIDATE_GRID else BodyMode.TYPING)
        if (allow) {
            scheduleDecode(expanded = true)
        } else {
            keyboardView?.candidateGrid?.stopDeleteRepeat()
        }
        refreshTopStrip()
    }

    override fun moveCursorByDpad(dir: Int): Boolean {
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
        if (candidateExpanded) {
            setCandidateExpanded(false)
            return
        }
        emitEvent(JSONObject().put("action", "switchSystem"))
    }

    override fun triggerVoice() {
        emitEvent(JSONObject().put("action", "hide"))
    }

    override fun toggleDrawer() {
        emitEvent(JSONObject().put("action", "switchSystem"))
    }

    override fun refreshTopStrip() {
        val kb = keyboardView ?: return
        if (secureField) {
            kb.setSecureCollapsed(true)
            return
        }
        if (kb.isTrackpadActive) {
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
            kb.topStrip.showCandidates(
                items = items,
                composing = composing,
                previewText = imeSession.preview,
                barOnly = composing,
                showLeftDrawerBtn = !composing,
                scrollResetKey = "${imeSession.raw}|${imeSession.generation}",
                isEnglishMode = false,
                allowExpand = composing && items.size > 4,
                isStale = imeSession.stale
            )
            return
        }
        kb.topStrip.showCandidates(
            items = emptyList(),
            composing = false,
            previewText = "",
            barOnly = false,
            showLeftDrawerBtn = true,
            scrollResetKey = "empty",
            isEnglishMode = false,
            allowExpand = false,
            isStale = false
        )
    }
}
