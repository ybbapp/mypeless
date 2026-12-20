package dev.mygo

import java.io.File
import java.net.URI
import java.nio.ByteBuffer
import java.security.MessageDigest

internal class IMEPackStore(private val root: File, private val rename: (String, String) -> Unit) {
    companion object {
        const val MAX_DOMAINS = 4
        private val SOURCE_PATTERN = Regex("[0-9a-f]{32}")
        private val DOMAIN_ID_PATTERN = Regex("[a-z0-9-]{1,64}")
        private val SHA_PATTERN = Regex("[0-9a-f]{64}")

        fun sha256Hex(bytes: ByteArray): String =
            MessageDigest.getInstance("SHA-256").digest(bytes)
                .joinToString("") { (it.toInt() and 255).toString(16).padStart(2, '0') }
    }

    data class Active(val source: String, val epoch: ULong)
    data class DomainRecommendation(
        val id: String,
        val rev: String,
        val bytes: Long,
        val sha: String,
        val url: String
    )

    private val activeFile = File(root, "active")
    private val domainsDir = File(root, "domains")
    private val recommendationsFile = File(domainsDir, "recommended.tsv")

    fun active(): Active {
        if (!activeFile.exists()) return Active("", 0uL)
        val fields = activeFile.readText().split(':')
        require(fields.size == 2 && (fields[0].isEmpty() || fields[0].matches(SOURCE_PATTERN)))
        return Active(fields[0], fields[1].toULong())
    }

    fun file(active: Active): File {
        require(active.source.matches(SOURCE_PATTERN))
        return File(root, active.source + "/personal-ime.pack")
    }

    fun read(active: Active): PinyinPack? {
        if (active.source.isEmpty()) return null
        val path = file(active)
        return if (path.exists()) PinyinPack.open(path, true) else null
    }

    fun domainFile(id: String): File {
        require(id.matches(DOMAIN_ID_PATTERN))
        return File(domainsDir, "$id.pack")
    }

    fun recommendations(): List<DomainRecommendation> {
        if (!recommendationsFile.exists()) return emptyList()
        return runCatching {
            recommendationsFile.readLines().mapNotNull { line ->
                if (line.isBlank()) return@mapNotNull null
                val cols = line.split('\t')
                if (cols.size != 5) return@mapNotNull null
                val id = cols[0]
                val rev = cols[1]
                val bytes = cols[2].toLongOrNull() ?: return@mapNotNull null
                val sha = cols[3]
                val url = cols[4]
                if (!validRecommendation(id, rev, bytes, sha, url)) return@mapNotNull null
                DomainRecommendation(id, rev, bytes, sha, url)
            }.take(MAX_DOMAINS)
        }.getOrDefault(emptyList())
    }

    private fun validRev(rev: String): Boolean {
        val value = rev.toULongOrNull() ?: return false
        return value > 0uL && value.toString() == rev
    }

    private fun validUrl(url: String): Boolean {
        if (url.isEmpty() || url.length > 512 || url.any { it.isWhitespace() }) return false
        val uri = runCatching { URI(url) }.getOrNull() ?: return false
        return uri.scheme == "https" && !uri.host.isNullOrEmpty() && uri.userInfo == null
    }

    private fun validRecommendation(id: String, rev: String, bytes: Long, sha: String, url: String): Boolean {
        if (!id.matches(DOMAIN_ID_PATTERN)) return false
        if (!validRev(rev)) return false
        if (bytes !in 96L..PinyinPack.DOMAIN_LIMIT.toLong()) return false
        if (!sha.matches(SHA_PATTERN)) return false
        if (!validUrl(url)) return false
        return true
    }

    private fun pruneObsoleteDomains(keep: Set<String>) {
        if (!domainsDir.isDirectory) return
        domainsDir.listFiles { f -> f.isFile && f.name.endsWith(".pack") }?.forEach { file ->
            val id = file.name.removeSuffix(".pack")
            if (id !in keep) file.delete()
        }
    }

    @Synchronized
    fun saveRecommendations(source: String, epoch: ULong, packs: List<DomainRecommendation>) {
        require(source.matches(SOURCE_PATTERN) && epoch > 0uL)
        require(Active(source, epoch) == active())
        require(packs.size <= MAX_DOMAINS)
        val seen = HashSet<String>()
        for (p in packs) {
            require(validRecommendation(p.id, p.rev, p.bytes, p.sha, p.url))
            require(seen.add(p.id))
        }
        val body = packs.joinToString("\n") { "${it.id}\t${it.rev}\t${it.bytes}\t${it.sha}\t${it.url}" }
        publish(recommendationsFile, body.encodeToByteArray())
        pruneObsoleteDomains(seen)
    }

    @Synchronized
    fun installDomain(rec: DomainRecommendation, bytes: ByteArray) {
        require(validRecommendation(rec.id, rec.rev, rec.bytes, rec.sha, rec.url))
        require(bytes.size.toLong() == rec.bytes)
        // Per Go wire contract, recommendation sha is the whole-file SHA-256.
        require(sha256Hex(bytes) == rec.sha)
        PinyinPack(
            ByteBuffer.wrap(bytes),
            personal = false,
            maxBytes = PinyinPack.DOMAIN_LIMIT
        )
        publish(domainFile(rec.id), bytes)
    }

    fun installedDomainIds(): List<String> {
        if (!domainsDir.isDirectory) return emptyList()
        val existing = domainsDir.listFiles { f -> f.isFile && f.name.endsWith(".pack") }
            ?.map { it.name.removeSuffix(".pack") }
            ?.filter { it.matches(DOMAIN_ID_PATTERN) }
            ?.toSet()
            .orEmpty()
        if (recommendationsFile.exists()) {
            val recOrder = recommendations().map { it.id }
            return recOrder.filter { it in existing }.take(MAX_DOMAINS)
        }
        return existing.sorted().take(MAX_DOMAINS)
    }

    fun readDomains(): List<PinyinPack> {
        return installedDomainIds().mapNotNull { id ->
            runCatching {
                PinyinPack.open(
                    domainFile(id),
                    personal = false,
                    maxBytes = PinyinPack.DOMAIN_LIMIT,
                    allowAnyRevision = true
                )
            }.getOrNull()
        }
    }

    fun domainsFingerprint(): String {
        val ids = installedDomainIds()
        if (ids.isEmpty()) return ""
        return ids.joinToString("|") { id ->
            val f = domainFile(id)
            "$id:${f.length()}:${f.lastModified()}"
        }
    }

    private fun publish(path: File, bytes: ByteArray) {
        val directory = requireNotNull(path.parentFile)
        directory.mkdirs()
        val temp = File.createTempFile("ime", ".tmp", directory)
        try {
            temp.outputStream().use {
                it.write(bytes)
                it.fd.sync()
            }
            rename(temp.path, path.path)
        } finally {
            temp.delete()
        }
    }

    // The host serializes all mutations. The IME process only reads immutable files.
    @Synchronized
    fun apply(
        op: String,
        source: String,
        epoch: ULong,
        base: Int = 0,
        rev: String = "",
        sha: String = "",
        bytes: ByteArray = byteArrayOf(),
        recommendations: List<DomainRecommendation> = emptyList()
    ) {
        if (op == "recommend") {
            saveRecommendations(source, epoch, recommendations)
            return
        }
        require(source.matches(SOURCE_PATTERN) && epoch > 0uL)
        val current = active()
        val requested = Active(source, epoch)
        when (op) {
            "select" -> {
                if (requested == current) return
                require(epoch > current.epoch)
                publish(activeFile, "$source:$epoch".encodeToByteArray())
            }
            "remove" -> {
                require(epoch > current.epoch || epoch == current.epoch && current.source.isEmpty())
                require(current.source.isEmpty() || current.source == source)
                publish(activeFile, ":$epoch".encodeToByteArray())
                val path = file(requested)
                check(path.delete() || !path.exists())
            }
            "install" -> {
                require(requested == current && base == 1)
                val pack = PinyinPack(ByteBuffer.wrap(bytes), true)
                require(pack.revision.toString() == rev && pack.sha == sha)
                val old = runCatching { read(current) }.getOrNull()
                if (old != null) {
                    if (pack.revision == old.revision && sha == old.sha) return
                    require(pack.revision > old.revision)
                }
                publish(file(current), bytes)
            }
            else -> error("Unknown IME operation")
        }
    }
}
