package dev.mygo

import android.content.Context
import android.os.SystemClock
import android.system.Os
import java.io.File
import java.io.FileInputStream

/**
 * Shared dictionary-pack loader and [PinyinDecoder] cache used by both [PinyinInput]
 * (system IME) and [EmbeddedKeyboardController] (in-app embedded keyboard).
 * Must be accessed from a single worker thread per owner instance.
 */
internal class SharedPinyinEngine(
    private val context: Context,
    private val store: IMEPackStore = IMEPackStore(File(context.noBackupFilesDir, "ime"), Os::rename)
) {
    private data class Version(val active: IMEPackStore.Active, val inode: Long)

    private val base by lazy { openAssetPack("ime/base-zh.pack", PinyinPack.BASE_LIMIT) }
    private val english by lazy { openAssetPack("ime/base-en.pack", PinyinPack.ENGLISH_LIMIT) }
    private val assoc by lazy { openAssetAssoc("ime/assoc-zh.pack") }

    private var loadedPersonalVersion: Version? = null
    private var loadedDomainsStamp: String = ""
    private var personalPack: PinyinPack? = null
    private var domainPacks: List<PinyinPack> = emptyList()
    private var cachedDecoder: PinyinDecoder? = null
    @Volatile private var forceReload: Boolean = true
    private var lastCheckElapsedMs: Long = 0L

    fun invalidatePackCache() {
        forceReload = true
    }

    private fun readVersion(): Version? = runCatching {
        val active = store.active()
        if (active.source.isEmpty()) null else Version(active, Os.stat(store.file(active).path).st_ino)
    }.getOrNull()

    private fun openAssetPack(assetPath: String, maxBytes: Int): PinyinPack? = runCatching {
        context.assets.openFd(assetPath).use { fd ->
            FileInputStream(fd.fileDescriptor).use {
                PinyinPack.map(it.channel, fd.startOffset, fd.length, personal = false, maxBytes = maxBytes)
            }
        }
    }.getOrNull()

    private fun openAssetAssoc(assetPath: String): AssocPack? = runCatching {
        context.assets.openFd(assetPath).use { fd ->
            FileInputStream(fd.fileDescriptor).use {
                AssocPack.map(it.channel, fd.startOffset, fd.length)
            }
        }
    }.getOrNull()

    fun decoder(): PinyinDecoder {
        val now = SystemClock.elapsedRealtime()
        val existing = cachedDecoder
        if (existing != null && !forceReload && (now - lastCheckElapsedMs) < STAMP_TTL_MS) {
            return existing
        }
        forceReload = false
        lastCheckElapsedMs = now
        var dirty = existing == null
        val version = readVersion()
        if (loadedPersonalVersion != version) {
            personalPack = version?.let { runCatching { store.read(it.active) }.getOrNull() }
            loadedPersonalVersion = version.takeIf { personalPack != null }
            dirty = true
        }
        val stamp = runCatching { store.domainsFingerprint() }.getOrDefault("")
        if (loadedDomainsStamp != stamp) {
            domainPacks = runCatching { store.readDomains() }.getOrDefault(emptyList())
            loadedDomainsStamp = stamp
            dirty = true
        }
        if (dirty) {
            cachedDecoder = PinyinDecoder(base, personalPack, domainPacks, english, assoc)
        }
        return cachedDecoder!!
    }

    companion object {
        private const val STAMP_TTL_MS = 5000L

        fun extractEnglishWord(before: String): String {
            if (before.isEmpty()) return ""
            var i = before.length
            while (i > 0) {
                val c = before[i - 1]
                if (c in 'a'..'z' || c in 'A'..'Z') i-- else break
            }
            if (i == before.length) return ""
            if (i > 0 && before[i - 1] in "./:_@#") return ""
            return before.substring(i)
        }
    }
}
