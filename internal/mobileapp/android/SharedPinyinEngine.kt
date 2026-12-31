package dev.mygo

import android.content.Context
import android.os.SystemClock
import android.system.Os
import java.io.File
import java.io.FileInputStream
import java.util.concurrent.atomic.AtomicLong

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

    private val bundledBase by lazy { openAssetPack("ime/base-zh.pack", PinyinPack.BASE_LIMIT) }
    private val bundledEnglish by lazy { openAssetPack("ime/base-en.pack", PinyinPack.ENGLISH_LIMIT) }
    private val bundledAssoc by lazy { openAssetAssoc("ime/assoc-zh.pack") }

    private var loadedBaseStamp: String = ""
    private var overrideBase: PinyinPack? = null
    private var overrideEnglish: PinyinPack? = null
    private var overrideAssoc: AssocPack? = null
    private var overrideLm: LanguageModelPack? = null
    private var lastSeenGlobalBaseVersion: Long = -1L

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

    private fun readBaseStamp(): String {
        val manifestFile = store.baseManifestFile
        if (!manifestFile.isFile) return ""
        return runCatching {
            val mStat = Os.stat(manifestFile.path)
            val sb = StringBuilder(128)
            sb.append(mStat.st_ino).append(':').append(mStat.st_mtime).append(':').append(mStat.st_size)
            for (id in IMEPackStore.BASE_PACK_IDS) {
                val f = store.basePackFile(id)
                sb.append('|').append(id).append(':')
                if (f.isFile) {
                    val pStat = Os.stat(f.path)
                    sb.append(pStat.st_ino).append(':').append(pStat.st_size)
                } else {
                    sb.append("missing")
                }
            }
            for (id in IMEPackStore.OPTIONAL_PACK_IDS) {
                val f = store.basePackFile(id)
                sb.append('|').append(id).append(':')
                if (f.isFile) {
                    val pStat = Os.stat(f.path)
                    sb.append(pStat.st_ino).append(':').append(pStat.st_size)
                } else {
                    sb.append("missing")
                }
            }
            sb.toString()
        }.getOrDefault("")
    }

    private fun loadOverrideBasePacks(baseStamp: String) {
        if (baseStamp.isEmpty()) {
            overrideBase = null
            overrideEnglish = null
            overrideAssoc = null
            overrideLm = null
            return
        }
        val manifest = runCatching { store.installedBaseManifest() }.getOrNull()
        if (manifest == null) {
            overrideBase = null
            overrideEnglish = null
            overrideAssoc = null
            overrideLm = null
            return
        }
        overrideBase = runCatching {
            PinyinPack.open(
                store.basePackFile(IMEPackStore.BASE_ID_ZH),
                personal = false,
                maxBytes = IMEPackStore.BASE_ZH_MAX_BYTES.toInt(),
                allowAnyRevision = true
            )
        }.getOrNull()
        overrideEnglish = runCatching {
            PinyinPack.open(
                store.basePackFile(IMEPackStore.BASE_ID_EN),
                personal = false,
                maxBytes = IMEPackStore.BASE_EN_MAX_BYTES.toInt(),
                allowAnyRevision = true
            )
        }.getOrNull()
        overrideAssoc = runCatching {
            AssocPack.open(store.basePackFile(IMEPackStore.BASE_ID_ASSOC))
        }.getOrNull()
        overrideLm = runCatching {
            val lmFile = store.basePackFile(IMEPackStore.OPTIONAL_ID_LM_ZH)
            if (lmFile.isFile) LanguageModelPack.open(lmFile) else null
        }.getOrNull()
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
        val globalVersion = globalBasePackVersion.get()
        val existing = cachedDecoder
        if (
            existing != null &&
            !forceReload &&
            globalVersion == lastSeenGlobalBaseVersion &&
            (now - lastCheckElapsedMs) < STAMP_TTL_MS
        ) {
            return existing
        }
        forceReload = false
        lastSeenGlobalBaseVersion = globalVersion
        lastCheckElapsedMs = now
        var dirty = existing == null
        val baseStamp = readBaseStamp()
        if (loadedBaseStamp != baseStamp) {
            loadOverrideBasePacks(baseStamp)
            loadedBaseStamp = baseStamp
            dirty = true
        }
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
            cachedDecoder = PinyinDecoder(
                overrideBase ?: bundledBase,
                personalPack,
                domainPacks,
                overrideEnglish ?: bundledEnglish,
                overrideAssoc ?: bundledAssoc,
                overrideLm
            )
        }
        return cachedDecoder!!
    }

    companion object {
        private const val STAMP_TTL_MS = 5000L
        private val globalBasePackVersion = AtomicLong(0L)

        fun notifyBasePacksUpdated() {
            globalBasePackVersion.incrementAndGet()
        }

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
