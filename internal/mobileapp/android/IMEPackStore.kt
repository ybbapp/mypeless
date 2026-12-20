package dev.mygo

import java.io.File
import java.nio.ByteBuffer

internal class IMEPackStore(private val root: File, private val rename: (String, String) -> Unit) {
    data class Active(val source: String, val epoch: ULong)
    private val activeFile = File(root, "active")
    private val sourcePattern = Regex("[0-9a-f]{32}")

    fun active(): Active {
        if (!activeFile.exists()) return Active("", 0uL)
        val fields = activeFile.readText().split(':')
        require(fields.size == 2 && (fields[0].isEmpty() || fields[0].matches(sourcePattern)))
        return Active(fields[0], fields[1].toULong())
    }

    fun file(active: Active): File {
        require(active.source.matches(sourcePattern))
        return File(root, active.source + "/personal-ime.pack")
    }

    fun read(active: Active): PinyinPack? {
        if (active.source.isEmpty()) return null
        val path = file(active)
        return if (path.exists()) PinyinPack.open(path, true) else null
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
    fun apply(op: String, source: String, epoch: ULong, base: Int = 0, rev: String = "",
              sha: String = "", bytes: ByteArray = byteArrayOf()) {
        require(source.matches(sourcePattern) && epoch > 0uL)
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
