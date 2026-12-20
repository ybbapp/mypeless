package dev.mygo

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.text.InputType
import android.text.TextUtils
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.View
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputConnection
import android.inputmethodservice.InputMethodService
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import java.util.concurrent.Executors
import kotlin.concurrent.thread

class MypelessIME : InputMethodService() {
    internal val input: PinyinInput = PinyinInput(this) {
        if (::keyboard.isInitialized) {
            if (voiceVisible || hostsVisible) keyboard.candidates.visibility = View.GONE
            else keyboard.renderCandidates()
        }
    }
    private val main = Handler(Looper.getMainLooper())
    private val probes = Executors.newFixedThreadPool(8)
    private val prefs by lazy { getSharedPreferences("mypeless_ime_config", MODE_PRIVATE) }
    private lateinit var keyboard: IMEKeyboard
    private lateinit var hostButton: TextView
    private lateinit var preview: TextView
    private lateinit var scroll: ScrollView
    private var choice = ""
    private var routes = listOf<ComputeRoute>()
    private var online = listOf<ComputeRoute>()
    private var pending = 0
    @Volatile private var scan = 0
    private var hostsVisible = false
    private var voiceVisible = false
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

    override fun onCreateInputView(): View {
        keyboard = IMEKeyboard(this)
        return keyboard
    }

    override fun onStartInput(info: EditorInfo, restarting: Boolean) {
        super.onStartInput(info, restarting)
        clearSession()
        input.start(info, password(info))
    }

    override fun onUpdateSelection(oldSelStart: Int, oldSelEnd: Int, newSelStart: Int, newSelEnd: Int,
                                   candidatesStart: Int, candidatesEnd: Int) {
        super.onUpdateSelection(oldSelStart, oldSelEnd, newSelStart, newSelEnd, candidatesStart, candidatesEnd)
        input.selection(newSelStart, newSelEnd, candidatesStart, candidatesEnd)
    }

    override fun onFinishInput() {
        input.finish()
        clearSession()
        super.onFinishInput()
    }

    override fun onStartInputView(info: EditorInfo, restarting: Boolean) {
        super.onStartInputView(info, restarting)
        keyboard.reset(info)
        choice = prefs.getString("keyboardChoice", "").orEmpty()
        discover()
        typing()
    }

    override fun onFinishInputView(finishingInput: Boolean) {
        scan++
        input.cancel()
        clearSession()
        if (::keyboard.isInitialized) keyboard.clearBody()
        super.onFinishInputView(finishingInput)
    }

    override fun onDestroy() {
        scan++
        clearSession()
        input.destroy()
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
                    updateHostButton()
                    if (hostsVisible) hostList()
                }
            }
        }
    }

    private fun target() = online.firstOrNull { choice.isEmpty() || it.id == choice }

    private fun hostTitle(): String {
        val route = activeRoute ?: target()
        val name = routes.firstOrNull { it.id == choice }?.name
        return when {
            route != null -> (if (choice.isEmpty()) "自动 · " else "") + route.name + " ▾"
            routes.isEmpty() -> "配对电脑 ▾"
            pending > 0 -> "查找电脑中…"
            else -> (name ?: "电脑") + "离线 ▾"
        }
    }

    private fun hostStatusColor(): Int = with(keyboard) {
        when {
            activeRoute != null || target() != null -> statusOnline
            routes.isNotEmpty() && pending > 0 -> statusScanning
            else -> statusOffline
        }
    }

    private fun updateHostButton() {
        if (!::hostButton.isInitialized) return
        hostButton.text = hostTitle()
        hostButton.setCompoundDrawables(keyboard.dotDrawable(hostStatusColor()), null, null, null)
    }

    private fun toolbar() = with(keyboard) {
        toolbar.removeAllViews()
        val hostEnabled = !busy && result.isEmpty()
        hostButton = toolbarButton(hostTitle(), 2.65f, pill = true, enabled = hostEnabled) {
            if (hostsVisible) typing() else if (!busy && result.isEmpty()) hostList()
        }.apply {
            gravity = Gravity.CENTER_VERTICAL or Gravity.START
            setPadding(dp(12), 0, dp(10), 0)
            compoundDrawablePadding = dp(7)
            setCompoundDrawables(dotDrawable(hostStatusColor()), null, null, null)
        }
        val returnToKeyboard = voiceVisible || hostsVisible
        toolbarButton(if (returnToKeyboard) "键盘" else "粘贴", 1.05f,
            tintText = if (returnToKeyboard) accentText else ink) {
            if (returnToKeyboard) typing()
            else input.settle { currentInputConnection?.performContextMenuAction(android.R.id.paste) }
        }
        toolbarButton("润色", 1.05f, enabled = !busy && !input.session.secure) { submit(true) }
        val voiceEnabled = !input.session.secure && (listening || !busy && result.isEmpty())
        toolbarButton(if (listening) "停止" else "语音", 1.25f,
            highlighted = !listening, dangerTone = listening, enabled = voiceEnabled) {
            if (listening) stop() else submit(false)
        }
    }

    private fun typing() {
        if (input.session.voice) input.cancel()
        clearSession()
        hostsVisible = false
        voiceVisible = false
        toolbar()
        keyboard.typing()
    }

    private fun choose(id: String) {
        choice = id
        prefs.edit().putString("keyboardChoice", id).apply()
        typing()
    }

    private fun hostList() {
        keyboard.candidates.visibility = View.GONE
        hostsVisible = true
        voiceVisible = false
        toolbar()
        with(keyboard) {
            clearBody()
            val header = row(height = toolbarHeight)
            key(header, "自动 · 最低延迟", 2.2f, highlighted = choice.isEmpty()) { choose("") }
            key(header, "刷新", 1f) {
                discover()
                hostList()
            }
            val list = LinearLayout(context).apply {
                orientation = LinearLayout.VERTICAL
                setPadding(dp(2), dp(4), dp(2), dp(2))
            }
            body.addView(ScrollView(context).apply { addView(list) },
                LinearLayout.LayoutParams(-1, 0, 1f))
            if (routes.isEmpty()) {
                list.addView(label("请先在 Mypeless 中配对电脑").apply {
                    textSize = 14f
                    setTextColor(secondaryInk)
                }, -1, unitHeight * 2)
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
                        radiusDp = 10,
                        hInsetDp = 1f,
                        vInsetDp = 3f,
                        border = if (isSelected) accent else cardBorder
                    )
                    setPadding(dp(13), dp(6), dp(13), dp(6))
                    setOnClickListener {
                        performHapticFeedback(HapticFeedbackConstants.KEYBOARD_TAP)
                        choose(host.id)
                    }
                }
                val title = label(host.name).apply {
                    gravity = Gravity.CENTER_VERTICAL or Gravity.START
                    textSize = 14.5f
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
                    textSize = 12.5f
                    typeface = mediumTypeface
                    setTextColor(dotColor)
                }
                item.addView(title, LinearLayout.LayoutParams(0, -2, 1f))
                item.addView(ip, LinearLayout.LayoutParams(-2, -2))
                item.addView(latency, LinearLayout.LayoutParams(-2, -2))
                list.addView(item, -1, unitHeight)
            }
        }
    }

    private fun show(text: String) {
        preview.text = text
        preview.setTextColor(if (text == "请说话…") keyboard.secondaryInk else keyboard.ink)
        val view = scroll
        view.post { view.fullScroll(View.FOCUS_DOWN) }
    }

    private fun voice(message: String, text: String = result) {
        hostsVisible = false
        keyboard.candidates.visibility = View.GONE
        voiceVisible = true
        toolbar()
        with(keyboard) {
            clearBody()
            val statusColor = when {
                listening -> danger
                busy -> accentText
                result.isNotEmpty() -> statusOnline
                else -> statusOffline
            }
            val header = label(message).apply {
                textSize = 13.5f
                typeface = mediumTypeface
                setTextColor(if (listening || busy) ink else secondaryInk)
                gravity = Gravity.CENTER_VERTICAL or Gravity.START
                setPadding(dp(10), 0, dp(10), 0)
                compoundDrawablePadding = dp(7)
                setCompoundDrawables(dotDrawable(statusColor), null, null, null)
            }
            body.addView(header, -1, dp(if (landscape) 28 else 34))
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
            body.addView(scroll, LinearLayout.LayoutParams(-1, 0, 1f).apply {
                setMargins(dp(4), dp(2), dp(4), dp(5))
            })
            show(text)
            val buttons = row()
            key(buttons, "放弃") { typing() }
            when {
                permissionNeeded -> key(buttons, "麦克风设置", 2f, highlighted = true) {
                    val intent = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName"))
                    runCatching { startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
                        .onFailure { voice("请打开系统设置 → 应用 → Mypeless → 权限") }
                }
                listening -> key(buttons, "停止录音", 2f, dangerTone = true) { stop() }
                busy -> key(buttons, "处理中…", 2f) {}.apply {
                    isEnabled = false
                    alpha = 0.45f
                }
                result.isNotEmpty() -> key(buttons, if (replace) "替换原文" else "插入", 2f, highlighted = true) { insert() }
                else -> key(buttons, "选择电脑", 2f, highlighted = true) { hostList() }
            }
        }
    }

    private fun stop() {
        listening = false
        recording?.stop()
        voice("正在识别…", preview.text.toString())
    }

    private fun password(info: EditorInfo): Boolean {
        val kind = info.inputType and (InputType.TYPE_MASK_CLASS or InputType.TYPE_MASK_VARIATION)
        return kind in listOf(InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD,
            InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD,
            InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_WEB_PASSWORD,
            InputType.TYPE_CLASS_NUMBER or InputType.TYPE_NUMBER_VARIATION_PASSWORD)
    }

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
        val input = result.ifEmpty { before }
        val ticket = ++generation
        fun update(block: () -> Unit) {
            main.post { if (generation == ticket) block() }
        }
        activeRoute = route
        busy = true
        permissionNeeded = false
        voice(if (polish) "正在润色…" else "正在连接麦克风…", if (polish) input else "")
        val phone = mypelessDeviceName(this)
        val app = editor.packageName.orEmpty()
        val delta: (String) -> Unit = { partial -> update { show(partial) } }
        val capture = if (polish) null else IMERecording(route, app, phone,
            checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED,
            started = { shared -> update {
                listening = true
                voice(if (shared) "共享麦克风 · 录音中" else "手机麦克风 · 录音中", "请说话…")
            } },
            preview = { partial -> update { if (listening) show(partial) } },
            finishing = { update { if (listening) stop() } },
            delta = delta)
        recording = capture
        thread {
            val response = runCatching { capture?.run() ?: route.polish(input, app, phone, delta) }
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
                    voice(when {
                        permissionNeeded -> "请在权限中允许 Mypeless 使用麦克风"
                        polish -> "润色失败，请检查电脑的 AI 设置"
                        else -> "识别失败，请检查麦克风或电脑连接"
                    })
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
        } finally {
            connection.endBatchEdit()
        }
        typing()
    }
}
