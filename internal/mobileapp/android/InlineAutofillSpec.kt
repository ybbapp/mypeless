package dev.mygo

import android.annotation.TargetApi
import android.content.Context
import android.content.res.Configuration
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.Icon
import android.os.Build
import android.os.Bundle
import android.util.Size
import android.util.TypedValue
import android.view.View
import android.view.inputmethod.InlineSuggestionsRequest
import android.widget.ImageView
import android.widget.inline.InlinePresentationSpec

/**
 * Pure Kotlin builder for Android 11+ (API 30+) Inline Autofill requests using the standard
 * AOSP `androidx.autofill.inline.ui.version:v1` Bundle wire format, with zero external Gradle
 * dependencies.
 *
 * Keys match AOSP Jetpack `androidx.autofill.inline` (`UiVersions`, `VersionUtils`,
 * `InlineSuggestionUi`, `ViewStyle`, `TextViewStyle`, `ImageViewStyle`, `BundledStyle`)
 * so Bitwarden, Google Password Manager, 1Password, and system SMS OTP autofill recognize
 * `v1` and render Slate-themed chips directly inside Mypeless TopStrip.
 */
internal object InlineAutofillSpec {
    // AOSP VersionUtils & UiVersions
    const val KEY_INLINE_UI_VERSIONS = "androidx.autofill.inline.ui.version:key"
    const val INLINE_UI_VERSION_1 = "androidx.autofill.inline.ui.version:v1"

    // AOSP InlineSuggestionUi.Style
    private const val KEY_STYLE_V1 = "style_v1"
    private const val KEY_CHIP_STYLE = "chip_style"
    private const val KEY_TITLE_STYLE = "title_style"
    private const val KEY_SUBTITLE_STYLE = "subtitle_style"
    private const val KEY_START_ICON_STYLE = "start_icon_style"
    private const val KEY_END_ICON_STYLE = "end_icon_style"
    private const val KEY_SINGLE_ICON_CHIP_STYLE = "single_icon_chip_style"
    private const val KEY_SINGLE_ICON_CHIP_ICON_STYLE = "single_icon_chip_icon_style"
    private const val KEY_LAYOUT_DIRECTION = "layout_direction"

    // AOSP ViewStyle
    private const val KEY_VIEW_STYLE = "view_style"
    private const val KEY_BACKGROUND = "background"
    private const val KEY_BACKGROUND_COLOR = "background_color"
    private const val KEY_PADDING = "padding"
    private const val KEY_LAYOUT_MARGIN = "layout_margin"

    // AOSP TextViewStyle
    private const val KEY_TEXT_VIEW_STYLE = "text_view_style"
    private const val KEY_TEXT_SIZE = "text_size"
    private const val KEY_TEXT_SIZE_UNIT = "text_size_unit"
    private const val KEY_TEXT_COLOR = "text_color"
    private const val KEY_TEXT_FONT_FAMILY = "text_font_family"
    private const val KEY_TEXT_FONT_STYLE = "text_font_style"

    // AOSP ImageViewStyle
    private const val KEY_IMAGE_VIEW_STYLE = "image_view_style"
    private const val KEY_IMAGE_SCALE_TYPE = "image_scale_type"
    private const val KEY_IMAGE_MAX_WIDTH = "image_max_width"
    private const val KEY_IMAGE_MAX_HEIGHT = "image_max_height"

    @TargetApi(Build.VERSION_CODES.R)
    fun createRequest(
        context: Context,
        uiExtras: Bundle,
        secure: Boolean
    ): InlineSuggestionsRequest? {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return null
        val supportedVersions = uiExtras.getStringArrayList(KEY_INLINE_UI_VERSIONS)
        if (!supportedVersions.isNullOrEmpty() && INLINE_UI_VERSION_1 !in supportedVersions) {
            return null
        }

        val res = context.resources
        val dm = res.displayMetrics
        val density = dm.density
        val landscape = res.configuration.orientation == Configuration.ORIENTATION_LANDSCAPE
        val dark = res.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK == Configuration.UI_MODE_NIGHT_YES

        val chipHeightPx = IMELayoutSpec.inlineChipHeightPx(landscape, density)
        val minWidthPx = IMELayoutSpec.inlineChipMinWidthPx(density)
        val maxWidthPx = IMELayoutSpec.inlineChipMaxWidthPx(dm.widthPixels, secure, density)
        val pinnedMinWidthPx = chipHeightPx.coerceAtMost(maxWidthPx)

        val stylesBundle = buildV1StylesBundle(context, dark, landscape, density)
        val chipSpec = InlinePresentationSpec.Builder(
            Size(minWidthPx, chipHeightPx),
            Size(maxWidthPx, chipHeightPx)
        ).setStyle(stylesBundle).build()

        // Optional pinned action spec (e.g., Bitwarden vault icon) fits compactly at chip height
        val pinnedSpec = InlinePresentationSpec.Builder(
            Size(pinnedMinWidthPx, chipHeightPx),
            Size(maxWidthPx, chipHeightPx)
        ).setStyle(stylesBundle).build()

        val maxCount = IMELayoutSpec.INLINE_MAX_SUGGESTION_COUNT
        val specs = ArrayList<InlinePresentationSpec>(maxCount).apply {
            repeat(maxCount - 1) { add(chipSpec) }
            add(pinnedSpec)
        }

        return InlineSuggestionsRequest.Builder(specs)
            .setMaxSuggestionCount(maxCount)
            .setSupportedLocales(res.configuration.locales)
            .build()
    }

    @TargetApi(Build.VERSION_CODES.R)
    private fun buildV1StylesBundle(
        context: Context,
        dark: Boolean,
        landscape: Boolean,
        density: Float
    ): Bundle {
        fun px(dp: Int) = IMELayoutSpec.dpToPx(dp, density)

        // Precision Slate palette matching IMEKeyboard.kt dark/light tokens
        val chipBgFallback = Color.parseColor(if (dark) "#1B2230" else "#FFFFFF")
        val titleColor = Color.parseColor(if (dark) "#F1F5F9" else "#0F172A")
        val subtitleColor = Color.parseColor(if (dark) "#94A3B8" else "#5B677A")

        val bgResName = if (dark) "mypeless_inline_chip_bg_dark" else "mypeless_inline_chip_bg_light"
        val bgResId = context.resources.getIdentifier(bgResName, "drawable", context.packageName)
        val bgIcon = if (bgResId != 0) Icon.createWithResource(context.packageName, bgResId) else null

        val chipHPad = px(if (landscape) 9 else 11)
        val chipStyle = buildViewStyle(
            backgroundIcon = bgIcon,
            backgroundColorFallback = chipBgFallback,
            padStart = chipHPad,
            padTop = 0,
            padEnd = chipHPad,
            padBottom = 0,
            marginStart = 0,
            marginTop = 0,
            marginEnd = 0,
            marginBottom = 0
        )

        val singleIconHPad = px(if (landscape) 6 else 8)
        val singleIconChipStyle = buildViewStyle(
            backgroundIcon = bgIcon,
            backgroundColorFallback = chipBgFallback,
            padStart = singleIconHPad,
            padTop = 0,
            padEnd = singleIconHPad,
            padBottom = 0,
            marginStart = 0,
            marginTop = 0,
            marginEnd = 0,
            marginBottom = 0
        )

        val titleStyle = buildTextViewStyle(
            color = titleColor,
            sizeSp = if (landscape) 12.5f else 13.5f,
            fontFamily = "sans-serif-medium",
            fontStyle = Typeface.NORMAL,
            marginStart = px(4),
            marginEnd = px(4)
        )

        val subtitleStyle = buildTextViewStyle(
            color = subtitleColor,
            sizeSp = if (landscape) 11f else 12f,
            fontFamily = "sans-serif",
            fontStyle = Typeface.NORMAL,
            marginStart = 0,
            marginEnd = px(4)
        )

        val startIconSize = px(if (landscape) 16 else 18)
        val startIconStyle = buildImageViewStyle(
            maxWidthPx = startIconSize,
            maxHeightPx = startIconSize,
            marginStart = 0,
            marginEnd = px(2)
        )

        val endIconSize = px(if (landscape) 14 else 16)
        val endIconStyle = buildImageViewStyle(
            maxWidthPx = endIconSize,
            maxHeightPx = endIconSize,
            marginStart = px(2),
            marginEnd = 0
        )

        val singleIconStyle = buildImageViewStyle(
            maxWidthPx = startIconSize,
            maxHeightPx = startIconSize,
            marginStart = 0,
            marginEnd = 0
        )

        val styleV1 = Bundle().apply {
            putBoolean(KEY_STYLE_V1, true)
            putInt(KEY_LAYOUT_DIRECTION, View.LAYOUT_DIRECTION_LTR)
            putBundle(KEY_CHIP_STYLE, chipStyle)
            putBundle(KEY_TITLE_STYLE, titleStyle)
            putBundle(KEY_SUBTITLE_STYLE, subtitleStyle)
            putBundle(KEY_START_ICON_STYLE, startIconStyle)
            putBundle(KEY_END_ICON_STYLE, endIconStyle)
            putBundle(KEY_SINGLE_ICON_CHIP_STYLE, singleIconChipStyle)
            putBundle(KEY_SINGLE_ICON_CHIP_ICON_STYLE, singleIconStyle)
        }

        return Bundle().apply {
            putStringArrayList(KEY_INLINE_UI_VERSIONS, arrayListOf(INLINE_UI_VERSION_1))
            putBundle(INLINE_UI_VERSION_1, styleV1)
        }
    }

    @TargetApi(Build.VERSION_CODES.R)
    private fun buildViewStyle(
        backgroundIcon: Icon?,
        backgroundColorFallback: Int,
        padStart: Int,
        padTop: Int,
        padEnd: Int,
        padBottom: Int,
        marginStart: Int,
        marginTop: Int,
        marginEnd: Int,
        marginBottom: Int
    ): Bundle = Bundle().apply {
        putBoolean(KEY_VIEW_STYLE, true)
        if (backgroundIcon != null) {
            putParcelable(KEY_BACKGROUND, backgroundIcon)
        } else {
            putInt(KEY_BACKGROUND_COLOR, backgroundColorFallback)
        }
        putIntArray(KEY_PADDING, intArrayOf(padStart, padTop, padEnd, padBottom))
        putIntArray(KEY_LAYOUT_MARGIN, intArrayOf(marginStart, marginTop, marginEnd, marginBottom))
    }

    private fun buildTextViewStyle(
        color: Int,
        sizeSp: Float,
        fontFamily: String,
        fontStyle: Int,
        marginStart: Int,
        marginEnd: Int
    ): Bundle = Bundle().apply {
        putBoolean(KEY_TEXT_VIEW_STYLE, true)
        putInt(KEY_TEXT_COLOR, color)
        putInt(KEY_TEXT_SIZE_UNIT, TypedValue.COMPLEX_UNIT_SP)
        putFloat(KEY_TEXT_SIZE, sizeSp)
        putString(KEY_TEXT_FONT_FAMILY, fontFamily)
        putInt(KEY_TEXT_FONT_STYLE, fontStyle)
        putIntArray(KEY_LAYOUT_MARGIN, intArrayOf(marginStart, 0, marginEnd, 0))
    }

    private fun buildImageViewStyle(
        maxWidthPx: Int,
        maxHeightPx: Int,
        marginStart: Int,
        marginEnd: Int
    ): Bundle = Bundle().apply {
        putBoolean(KEY_IMAGE_VIEW_STYLE, true)
        putInt(KEY_IMAGE_MAX_WIDTH, maxWidthPx)
        putInt(KEY_IMAGE_MAX_HEIGHT, maxHeightPx)
        putString(KEY_IMAGE_SCALE_TYPE, ImageView.ScaleType.FIT_CENTER.name)
        putIntArray(KEY_LAYOUT_MARGIN, intArrayOf(marginStart, 0, marginEnd, 0))
    }
}
