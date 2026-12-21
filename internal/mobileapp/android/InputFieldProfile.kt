package dev.mygo

/**
 * Pure Kotlin input field classification and clipboard formatting logic for Mypeless Android IME.
 *
 * Kept free of android.* dependencies so JVM unit tests (PinyinTest.kt) can thoroughly verify
 * EditorInfo.inputType parsing, temporary English overrides, preference preservation, and OTP
 * clipboard prompts without a device or Robolectric.
 */
internal enum class InitialKeyboardMode {
    LETTERS,
    NUMPAD
}

internal enum class NumpadVariant {
    NUMBER,
    PHONE,
    DATETIME
}

internal data class InputFieldProfile(
    val secure: Boolean,
    val initialMode: InitialKeyboardMode,
    val numpadVariant: NumpadVariant?,
    val forceAsciiEnglish: Boolean,
    val numericField: Boolean,
    val disablePinyin: Boolean
) {
    /**
     * Computes effective Chinese/English mode for this field without mutating the user's
     * persisted language preference (`preferChinese`).
     */
    fun effectiveChinese(preferChinese: Boolean): Boolean =
        if (secure || forceAsciiEnglish || disablePinyin) false else preferChinese

    /**
     * Only normal text fields persist manual 中/英 toggles to `preferChinese`.
     * Temporary ASCII fields (email, URI, password, numeric) never overwrite user preference.
     */
    fun shouldPersistLanguageToggle(): Boolean =
        !secure && !forceAsciiEnglish && !disablePinyin

    companion object {
        // Standard Android InputType bitmasks (stable public Android ABI)
        const val TYPE_MASK_CLASS = 0x0000000f
        const val TYPE_MASK_VARIATION = 0x00000ff0

        const val TYPE_CLASS_TEXT = 0x00000001
        const val TYPE_CLASS_NUMBER = 0x00000002
        const val TYPE_CLASS_PHONE = 0x00000003
        const val TYPE_CLASS_DATETIME = 0x00000004

        const val TYPE_TEXT_VARIATION_URI = 0x00000010
        const val TYPE_TEXT_VARIATION_EMAIL_ADDRESS = 0x00000020
        const val TYPE_TEXT_VARIATION_PASSWORD = 0x00000080
        const val TYPE_TEXT_VARIATION_VISIBLE_PASSWORD = 0x00000090
        const val TYPE_TEXT_VARIATION_WEB_EMAIL_ADDRESS = 0x000000d0
        const val TYPE_TEXT_VARIATION_WEB_PASSWORD = 0x000000e0

        const val TYPE_NUMBER_VARIATION_PASSWORD = 0x00000010

        fun classify(inputType: Int): InputFieldProfile {
            val klass = inputType and TYPE_MASK_CLASS
            val variation = inputType and TYPE_MASK_VARIATION
            val isPassword = when (klass) {
                TYPE_CLASS_TEXT -> variation == TYPE_TEXT_VARIATION_PASSWORD ||
                    variation == TYPE_TEXT_VARIATION_VISIBLE_PASSWORD ||
                    variation == TYPE_TEXT_VARIATION_WEB_PASSWORD
                TYPE_CLASS_NUMBER -> variation == TYPE_NUMBER_VARIATION_PASSWORD
                else -> false
            }
            val numpadVariant = when (klass) {
                TYPE_CLASS_NUMBER -> NumpadVariant.NUMBER
                TYPE_CLASS_PHONE -> NumpadVariant.PHONE
                TYPE_CLASS_DATETIME -> NumpadVariant.DATETIME
                else -> null
            }
            val isNumeric = numpadVariant != null
            val isAsciiText = klass == TYPE_CLASS_TEXT && (
                variation == TYPE_TEXT_VARIATION_EMAIL_ADDRESS ||
                    variation == TYPE_TEXT_VARIATION_WEB_EMAIL_ADDRESS ||
                    variation == TYPE_TEXT_VARIATION_URI
                )
            return InputFieldProfile(
                secure = isPassword,
                initialMode = if (isNumeric) InitialKeyboardMode.NUMPAD else InitialKeyboardMode.LETTERS,
                numpadVariant = numpadVariant,
                forceAsciiEnglish = isPassword || isAsciiText || isNumeric,
                numericField = isNumeric,
                disablePinyin = isPassword || isNumeric
            )
        }

        /**
         * Identifies short numeric verification codes (4-8 ASCII digits, allowing optional single
         * spaces or dashes such as "123 456" or "123-456") from non-sensitive clipboard text.
         */
        fun isLikelyOtpCode(text: String): Boolean {
            val trimmed = text.trim()
            if (trimmed.isEmpty() || trimmed.length > 12) return false
            var digits = 0
            for (ch in trimmed) {
                when {
                    ch in '0'..'9' -> digits++
                    ch == ' ' || ch == '-' -> Unit
                    else -> return false
                }
            }
            return digits in 4..8
        }

        /**
         * Formats the TopStrip quick-paste capsule label for non-sensitive clipboard entries.
         * Sensitive clips (`EXTRA_IS_SENSITIVE`) must never pass plaintext here.
         */
        fun formatClipboardPrompt(raw: String, numericField: Boolean): String {
            val compact = raw.trim().replace(Regex("\\s+"), " ")
            if (numericField && isLikelyOtpCode(compact)) {
                return "📋 粘贴验证码 $compact"
            }
            val summary = if (compact.length > 16) compact.take(16) + "…" else compact
            return "📋 $summary"
        }
    }
}
