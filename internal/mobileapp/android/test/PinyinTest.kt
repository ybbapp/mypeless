package dev.mygo

import java.io.File
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.security.MessageDigest

// Compile with Pinyin{Pack,Decoder,Session}.kt and IMEPackStore.kt, then pass the M1 testdata/ime directory.
private fun ByteArray.rehash(): ByteArray {
    fill(0, 64, 96)
    MessageDigest.getInstance("SHA-256").digest(this).copyInto(this, 64)
    return this
}

private fun rejected(block: () -> Unit) = check(runCatching(block).isFailure)

private fun storage(directory: File, personal: ByteArray, empty: ByteArray) {
    val source = "0123456789abcdef0123456789abcdef"
    val other = "a".repeat(32)
    var fail = false
    val store = IMEPackStore(directory) { from, to ->
        check(!fail)
        Files.move(File(from).toPath(), File(to).toPath(), StandardCopyOption.ATOMIC_MOVE)
    }
    fun install(bytes: ByteArray, epoch: ULong = 1uL) {
        val pack = PinyinPack(ByteBuffer.wrap(bytes), true)
        store.apply("install", source, epoch, 1, pack.revision.toString(), pack.sha, bytes)
    }
    rejected { store.apply("select", "../$source", 1uL) }
    rejected { install(personal) }
    store.apply("select", source, 1uL)
    install(personal)
    install(personal)
    check(store.read(store.active())!!.sha == "386b68bdac8f31ef5bf0e1cb68fa0073de988823bce1ad90825891081a4f6b80")
    rejected { store.apply("install", source, 1uL, 1, "1", "wrong", personal) }
    rejected { install(personal.clone().apply { this[104] = 2 }.rehash()) }
    fail = true
    rejected { install(empty) }
    check(store.read(store.active())!!.revision == 1uL)
    fail = false
    install(empty)
    rejected { install(personal) }
    store.apply("select", other, 2uL)
    rejected { install(empty, 2uL) }
    rejected { store.apply("select", source, 1uL) }
    store.apply("select", source, 3uL)
    check(store.read(store.active())!!.lookup("gyy", true).exact.isEmpty())
    store.apply("remove", source, 4uL)
    rejected { install(empty, 3uL) }
    check(store.active() == IMEPackStore.Active("", 4uL))
    check(!File(directory, "$source/personal-ime.pack").exists())
}

private fun events(decoder: PinyinDecoder) {
    val writes = mutableListOf<String>()
    var ok = true
    var overflow = false
    val s = PinyinSession({ if (ok) writes.add(it) else false }, { writes.add("DEL") }, { writes.add("ENTER") }, { overflow = true })
    fun query() {
        val choices = if (s.composing) decoder.decode(s.raw, s.generation, s.previous) else decoder.next(s.previous, s.generation)
        s.accept(s.generation, choices)
    }
    fun type(keys: String) {
        keys.forEach { s.type(it.toString()) }
        query()
    }
    type("BEI'jing")
    val old = s.visible.last()
    check(s.choose(old) && s.preview == "北jing")
    s.backspace()
    check(s.preview == "bei'jing" && !s.choose(old))
    query()
    s.choose(s.visible.last())
    s.type("a")
    s.backspace()
    check(s.preview == "北jing")
    s.returnKey()
    check(writes.single() == "北jing")
    type("bei'jing")
    s.choose(s.visible.last())
    query()
    s.type(" ")
    check(writes.last() == "北京" && writes.size == 2)
    query()
    check(s.visible.isEmpty()) // The last confirmed word was 京.
    type("beijing")
    s.type(" ")
    query()
    s.backspace()
    check(writes.last() == "DEL" && s.visible.isEmpty())
    type("ceshi")
    repeat(10) { s.turn(1) }
    check(s.page == 6 && !s.more)
    repeat(10) { s.turn(-1) }
    check(s.page == 0)
    s.turn(1)
    val first = s.visible.first().text
    s.type(" ")
    check(writes.last() == first)
    type("beijing")
    s.type(" ")
    query()
    check(s.visible.first().text == "大学")
    s.choose(s.visible.first())
    check(writes.takeLast(2) == listOf("北京", "大学"))
    type("beijing")
    s.type(" ")
    query()
    s.type(" ")
    check(writes.last() == " " && s.visible.isEmpty())
    type("nihao")
    s.type("。")
    check(writes.takeLast(2) == listOf("泥好", "。"))
    type("nh")
    ok = false
    check(!s.settle() && s.composing && !s.toggle())
    ok = true
    check(s.settle() && writes.last() == "泥好")
    type("ni")
    check(s.toggle() && writes.last() == "你")
    s.type("A")
    check(writes.last() == "A" && s.toggle())
    type("ni")
    ok = false
    check(!s.beginVoice() && s.preview == "ni")
    ok = true
    val stale = s.visible
    check(s.beginVoice() && writes.last() == "ni")
    s.type("x")
    s.reset()
    s.accept(stale.first().generation, stale)
    check(s.visible.isEmpty() && !s.composing)
    s.type("a")
    s.backspace()
    check(!s.composing && writes.last() == "ni")
    s.backspace()
    s.returnKey()
    check(writes.takeLast(2) == listOf("DEL", "ENTER"))
    repeat(65) { s.type("z") }
    check(overflow && s.raw.length == 64)
    s.type(" ")
    check(writes.last() == "z".repeat(64))
    type("bei'jing")
    s.choose(s.visible.last())
    val count = writes.size
    s.reset()
    check(s.preview.isEmpty() && s.previous.isEmpty() && writes.size == count)
    s.reset(true)
    s.type("X")
    check(!s.toggle() && !s.beginVoice() && !s.composing && writes.last() == "X")
}

fun main(args: Array<String>) {
    val dir = File(args.firstOrNull() ?: "testdata/ime")
    val baseFile = File(dir, "base-sample.pack")
    val base = PinyinPack.open(baseFile, false)
    val personal = File(dir, "personal-sample.pack").readBytes()
    val empty = File(dir, "personal-empty.pack").readBytes()
    val decoder = PinyinDecoder(base, PinyinPack(ByteBuffer.wrap(personal), true))
    val plain = PinyinDecoder(base, null)
    for (key in listOf("nihao", "nh")) {
        check(plain.decode(key, 42).first().text == "你好")
        check(decoder.decode(key, 42).map { it.text } == listOf("泥好", "你好", "你"))
    }
    for ((key, value) in mapOf("ni" to "你", "hao" to "好", "beij" to "北京", "bjdx" to "北京大学",
        "beijingdaxue" to "北京大学", "daxue" to "大学", "bei'jing" to "北京", "chongqing" to "重庆",
        "gyy" to "Go语言", "goyuyan" to "Go语言", "xing" to "行", "hang" to "行", "nihaobeijing" to "泥好北京")) {
        val item = decoder.decode(key, 42).first()
        check(item.text == value && item.consumed == key.length && item.generation == 42L) { "$key $item" }
    }
    check(decoder.decode("bei'jing", 42).last().consumed == 4)
    check(decoder.decode("bjdx", 42).first().last == "北京大学")
    check(base.next("北京") == listOf("大学" to 1024))
    check(base.lookup("beij", false).prefix.any { it.text == "北京" })
    val block = decoder.decode("ceshi", 42)
    check(block.size == 32 && block.first().text == "测试511")
    val bytes = baseFile.readBytes()
    val offsetFile = Files.createTempFile("apk-asset", ".bin").toFile()
    try {
        offsetFile.writeBytes(ByteArray(123) + bytes + ByteArray(13))
        offsetFile.inputStream().use {
            val mapped = PinyinPack.map(it.channel, 123, bytes.size.toLong(), false)
            check(mapped.sha == base.sha)
            rejected { PinyinPack.map(it.channel, 150, bytes.size.toLong(), false) }
        }
    } finally {
        offsetFile.delete()
    }
    // Disable the whole-word reading while preserving the fixture's index order.
    val split = bytes.clone()
    val key = "beijingdaxue".encodeToByteArray()
    val position = split.indices.first { i -> key.indices.all { split[i + it] == key[it] } }
    split[position + key.lastIndex] = 'f'.code.toByte()
    val splitBase = PinyinPack(ByteBuffer.wrap(split.rehash()), false)
    check(splitBase.lookup("beijingdaxue", false).exact.isEmpty())
    val sentence = PinyinDecoder(splitBase, null).decode("beijingdaxue", 42).first()
    check(sentence.text == "北京大学" && sentence.last == "大学" && sentence.consumed == 12)
    for (offset in listOf(8, 21356, 102, 96, 120, 27, 40, 65, 29872)) {
        val bad = bytes.clone()
        bad[offset] = bad[offset].toInt().inv().toByte()
        if (offset != 65) bad.rehash()
        rejected { PinyinPack(ByteBuffer.wrap(bad), false) }
    }
    rejected { PinyinPack(ByteBuffer.wrap(bytes.copyOf(bytes.size - 1)), false) }
    val high = personal.clone()
    ByteBuffer.wrap(high).order(ByteOrder.LITTLE_ENDIAN).putLong(16, -1)
    check(PinyinPack(ByteBuffer.wrap(high.rehash()), true).revision == ULong.MAX_VALUE)
    events(decoder)
    val temp = Files.createTempDirectory("ime-test").toFile()
    try {
        storage(temp, personal, empty)
    } finally {
        temp.deleteRecursively()
    }
    if (args.size > 1) {
        val production = PinyinDecoder(PinyinPack.open(File(args[1]), false), null)
        for ((key, value) in mapOf("nihao" to "你好", "beijing" to "北京", "bei'jing" to "北京",
            "bjdx" to "北京大学", "beijingdaxue" to "北京大学", "jintiantianqi" to "今天天气")) {
            val first = production.decode(key, 1).first()
            println("$key ${first.text}")
            check(first.text == value && first.consumed == key.length) { "$key $first" }
        }
        println("Full dictionary checks passed")
    }
    println("MPY1, decoder, session and storage checks passed")
}
