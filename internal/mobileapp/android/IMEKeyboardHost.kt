package dev.mygo

import android.content.Context
import android.view.inputmethod.EditorInfo

/**
 * Shared host contract for [IMEKeyboard], [TopStrip], [CandidateBar], and [CandidateGridPanel].
 * Implemented by both the system [MypelessIME] service and the in-app [EmbeddedKeyboardController].
 */
internal interface IMEKeyboardHost {
    val hostContext: Context
    val imeSession: PinyinSession
    val currentEditorInfo: EditorInfo? get() = null

    fun imeTextBeforeCursor(maxChars: Int): String = ""
    fun imeType(text: String)
    fun imeCommitDirect(text: String)
    fun imeReplaceTrailingSpaceWithPeriod(): Boolean = false
    fun imeBackspace()
    fun imeReturnKey()
    fun imeToggleLanguage(onAfter: () -> Unit)
    fun imeSettle(onAfter: () -> Unit) = onAfter()
    fun imeApplyEnglishSuggestion(item: Candidate) = Unit

    fun onCandidatePicked(item: Candidate)
    fun setCandidateExpanded(expanded: Boolean)
    fun moveCursorByDpad(dir: Int): Boolean
    fun showSystemImePicker()

    fun onUserTypingKey() = Unit
    fun dismissVoiceRevertOffer(refresh: Boolean = true) = Unit
    fun onTrackpadStateChanged(active: Boolean) = Unit
    fun setOneHandedMode(mode: OneHandedMode) = Unit
    fun refreshTopStrip() = Unit
    fun onDismissSuggestionsOrDrawer() = Unit

    // System IME TopStrip actions (no-op in embedded in-app keyboard host).
    fun cancelVoiceAndReturn() = Unit
    fun returnToTyping() = Unit
    fun toggleDrawerHostPicker() = Unit
    fun openMainAppSettings() = Unit
    fun triggerVoice() = Unit
    fun toggleDrawer() = Unit
    fun pasteSyncedClipboard() = Unit
    fun pasteQuickClipboard() = Unit
    fun pasteQuickClipboardLink() = Unit
    fun dismissSyncedClipboard() = Unit
    fun dismissQuickClipboard() = Unit
    fun revertPolishedToRaw() = Unit
    fun triggerPolish() = Unit
}
