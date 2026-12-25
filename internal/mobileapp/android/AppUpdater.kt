package dev.mygo

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.FileProvider
import org.json.JSONObject
import java.io.File

internal class AppUpdater(private val context: Context) {
    companion object {
        private const val UPDATES_SUBDIR = "updates"
        private const val APK_MIME = "application/vnd.android.package-archive"
        private const val STALE_MAX_AGE_MS = 3L * 24L * 60L * 60L * 1000L
    }

    @Volatile private var pendingInstallPath: String = ""
    @Volatile private var awaitingPermissionReturn: Boolean = false

    private fun updatesDir(): File {
        val dir = File(context.cacheDir, UPDATES_SUBDIR)
        if (!dir.exists()) {
            dir.mkdirs()
        }
        return dir
    }

    private fun fileProviderAuthority(): String = "${context.packageName}.mygo.files"

    fun canRequestPackageInstalls(): Boolean {
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            context.packageManager.canRequestPackageInstalls()
        } else {
            true
        }
    }

    fun cacheInfo(keepPath: String = ""): JSONObject {
        val dir = updatesDir()
        cleanup(keepPath = keepPath, maxAgeMs = STALE_MAX_AGE_MS)
        return JSONObject()
            .put("cacheDir", dir.absolutePath)
            .put("canInstallPackages", canRequestPackageInstalls())
    }

    fun cleanup(keepPath: String = "", maxAgeMs: Long = 0L): Int {
        val dir = updatesDir()
        val keepCanonical = if (keepPath.isNotBlank()) {
            runCatching { File(keepPath).canonicalPath }.getOrNull()
        } else {
            null
        }
        val now = System.currentTimeMillis()
        val entries = dir.listFiles() ?: return 0
        var removed = 0
        for (entry in entries) {
            if (!entry.isFile) continue
            val name = entry.name.lowercase()
            if (!name.endsWith(".apk") && !name.endsWith(".part")) continue
            val entryCanonical = runCatching { entry.canonicalPath }.getOrNull() ?: continue
            if (keepCanonical != null && entryCanonical == keepCanonical) continue
            if (maxAgeMs > 0L && now - entry.lastModified() < maxAgeMs) continue
            if (entry.delete()) {
                removed++
            }
        }
        return removed
    }

    private fun resolveVerifiedApk(rawPath: String): File? {
        if (rawPath.isBlank()) return null
        val dirCanonical = runCatching { updatesDir().canonicalFile }.getOrNull() ?: return null
        val candidate = runCatching { File(rawPath).canonicalFile }.getOrNull() ?: return null
        val dirPrefix = dirCanonical.path + File.separator
        if (!candidate.path.startsWith(dirPrefix)) return null
        if (!candidate.isFile || !candidate.name.lowercase().endsWith(".apk") || candidate.length() <= 0L) {
            return null
        }
        return candidate
    }

    fun prepareInstall(rawPath: String): Pair<File?, Boolean> {
        val file = resolveVerifiedApk(rawPath) ?: return Pair(null, false)
        if (!canRequestPackageInstalls()) {
            pendingInstallPath = file.absolutePath
            return Pair(file, true)
        }
        return Pair(file, false)
    }

    fun launchInstaller(file: File) {
        val uri = FileProvider.getUriForFile(context, fileProviderAuthority(), file)
        val intent = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, APK_MIME)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        val launcher: Context = PluginHost.activity ?: context
        launcher.startActivity(intent)
        pendingInstallPath = ""
        awaitingPermissionReturn = false
    }

    fun openInstallPermissionSettings(rawPendingPath: String = ""): Boolean {
        if (rawPendingPath.isNotBlank()) {
            val file = resolveVerifiedApk(rawPendingPath)
            if (file != null) {
                pendingInstallPath = file.absolutePath
            }
        }
        awaitingPermissionReturn = true
        val packageUri = Uri.parse("package:${context.packageName}")
        val primaryIntent = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, packageUri).apply {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
        } else {
            Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, packageUri).apply {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
        }
        val fallbackIntent = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, packageUri).apply {
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        val launcher: Context = PluginHost.activity ?: context
        val startedPrimary = runCatching {
            launcher.startActivity(primaryIntent)
            true
        }.getOrDefault(false)
        if (startedPrimary) return true
        val startedFallback = runCatching {
            launcher.startActivity(fallbackIntent)
            true
        }.getOrDefault(false)
        if (!startedFallback) {
            awaitingPermissionReturn = false
        }
        return startedFallback
    }

    fun onActivityResumed() {
        if (!awaitingPermissionReturn) return
        val allowed = canRequestPackageInstalls()
        val path = pendingInstallPath
        if (!allowed) {
            awaitingPermissionReturn = false
            PluginHost.emit(
                "remoteinput",
                "installPermissionResult",
                JSONObject().put("allowed", false).put("pendingPath", path)
            )
            return
        }
        awaitingPermissionReturn = false
        PluginHost.emit(
            "remoteinput",
            "installPermissionResult",
            JSONObject().put("allowed", true).put("pendingPath", path)
        )
    }
}
