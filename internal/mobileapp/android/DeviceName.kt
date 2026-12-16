package dev.mygo

import android.content.Context
import android.os.Build
import android.provider.Settings

internal fun mypelessDeviceName(context: Context): String {
    val saved = try { Settings.Global.getString(context.contentResolver, Settings.Global.DEVICE_NAME) } catch (_: Exception) { null }
    if (!saved.isNullOrBlank()) return saved.trim()
    val brand = Build.MANUFACTURER.ifBlank { Build.BRAND }
    val model = Build.MODEL
    if (brand.isBlank()) return model.trim().ifBlank { "Android" }
    if (model.isBlank()) return brand.trim()
    return if (model.trim().startsWith(brand.trim(), ignoreCase = true)) model.trim() else "${brand.trim()} ${model.trim()}"
}
