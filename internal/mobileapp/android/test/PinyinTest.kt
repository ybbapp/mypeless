package dev.mygo

import com.sun.net.httpserver.HttpServer
import java.io.ByteArrayOutputStream
import java.io.File
import java.net.InetSocketAddress
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.security.MessageDigest
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference

// Compile with Pinyin{Pack,Decoder,Session}.kt, AssocPack.kt, IMEPackStore.kt, UserLexiconStore.kt, SyncedClipboardStore.kt, IMELayoutSpec.kt, InputFieldProfile.kt, ClipboardLinkExtractor.kt, and VoicePopQueue.kt, then pass the testdata/ime directory.
private fun ByteArray.rehash(): ByteArray {
    fill(0, 64, 96)
    MessageDigest.getInstance("SHA-256").digest(this).copyInto(this, 64)
    return this
}

private fun ByteArray.rehashMpa1(): ByteArray {
    fill(0, 32, 64)
    MessageDigest.getInstance("SHA-256").digest(this).copyInto(this, 32)
    return this
}

private fun rejected(block: () -> Unit) = check(runCatching(block).isFailure)

private data class BuildWord(
    val text: String,
    val freq: Int,
    val readings: List<Pair<String, String>>,
    val pinned: Boolean = false,
    val edges: List<Pair<String, Int>> = emptyList()
)

private data class RouteSample(val id: String, val ip: String, val sameSubnet: Boolean, val latency: Long)

private fun buildMpy1(personal: Boolean, revision: Long, inputWords: List<BuildWord>): ByteArray {
    val words = inputWords.sortedWith { a, b -> compareUTF8(a.text, b.text) }
    val wordIndex = words.withIndex().associate { it.value.text to it.index }
    val pool = ByteArrayOutputStream()
    fun addPool(s: String): Pair<Int, Int> {
        val bytes = s.encodeToByteArray()
        val off = pool.size()
        pool.write(bytes)
        return off to bytes.size
    }

    data class WordRec(val off: Int, val len: Int, val flags: Int, val freq: Int, val edgeStart: Int, val edgeCount: Int, val bonus: Int)
    data class ReadingRec(val wordId: Int, val fullOff: Int, val shortOff: Int, val fullLen: Int, val shortLen: Int, val full: String, val short: String)
    data class EdgeRec(val targetId: Int, val weight: Int)

    val wordRecs = ArrayList<WordRec>(words.size)
    val readingRecs = ArrayList<ReadingRec>()
    val edgeRecs = ArrayList<EdgeRec>()

    for (w in words) {
        val (off, len) = addPool(w.text)
        val flags = if (personal && w.pinned) 1 else 0
        val bonus = (if (personal) 256 else 0) + flags * 512
        wordRecs.add(WordRec(off, len, flags, w.freq, 0, 0, bonus))
    }
    for ((wid, w) in words.withIndex()) {
        val sortedReadings = w.readings.sortedWith(compareBy<Pair<String, String>> { it.first }.thenBy { it.second })
        for ((full, short) in sortedReadings) {
            val (fo, fl) = addPool(full)
            val (so, sl) = addPool(short)
            readingRecs.add(ReadingRec(wid, fo, so, fl, sl, full, short))
        }
        val start = edgeRecs.size
        val sortedEdges = w.edges.sortedWith(compareByDescending<Pair<String, Int>> { it.second }.thenComparator { a, b -> compareUTF8(a.first, b.first) })
        for ((target, weight) in sortedEdges) {
            edgeRecs.add(EdgeRec(wordIndex.getValue(target), weight))
        }
        wordRecs[wid] = wordRecs[wid].copy(edgeStart = start, edgeCount = sortedEdges.size)
    }

    fun priority(a: Int, b: Int): Int {
        val wa = wordRecs[readingRecs[a].wordId]
        val wb = wordRecs[readingRecs[b].wordId]
        if (wb.bonus != wa.bonus) return wb.bonus - wa.bonus
        if (wb.freq != wa.freq) return wb.freq - wa.freq
        return a - b
    }

    fun buildIndex(short: Boolean): List<Pair<Int, Int>> {
        val ids = readingRecs.indices.sortedWith(compareBy<Int> { if (short) readingRecs[it].short else readingRecs[it].full }.thenBy { it })
        val out = ArrayList<Pair<Int, Int>>(ids.size)
        var i = 0
        while (i < ids.size) {
            val end = minOf(i + 256, ids.size)
            var best = ids[i]
            for (j in i + 1 until end) {
                if (priority(ids[j], best) < 0) best = ids[j]
            }
            for (j in i until end) out.add(ids[j] to best)
            i = end
        }
        return out
    }

    val fullIdx = buildIndex(false)
    val shortIdx = buildIndex(true)
    val poolBytes = pool.toByteArray()
    val totalSize = 96 + 24 * wordRecs.size + 32 * readingRecs.size + 8 * edgeRecs.size + poolBytes.size
    val buf = ByteBuffer.allocate(totalSize).order(ByteOrder.LITTLE_ENDIAN)
    buf.put("MPY1".toByteArray(Charsets.US_ASCII))
    buf.putShort(1)
    buf.put(if (personal) 1 else 0)
    buf.put(96)
    buf.putInt(1) // baseVersion
    buf.putInt(totalSize)
    buf.putLong(revision)
    buf.putInt(wordRecs.size)
    buf.putInt(readingRecs.size)
    buf.putInt(edgeRecs.size)
    buf.putInt(poolBytes.size)
    buf.position(96)
    for (w in wordRecs) {
        buf.putInt(w.off); buf.putShort(w.len.toShort()); buf.putShort(w.flags.toShort())
        buf.putInt(w.freq); buf.putInt(w.edgeStart); buf.putShort(w.edgeCount.toShort())
        buf.putShort(w.bonus.toShort()); buf.putInt(0)
    }
    for (r in readingRecs) {
        buf.putInt(r.wordId); buf.putInt(r.fullOff); buf.putInt(r.shortOff)
        buf.put(r.fullLen.toByte()); buf.put(r.shortLen.toByte()); buf.putShort(0)
    }
    for ((id, best) in fullIdx) { buf.putInt(id); buf.putInt(best) }
    for ((id, best) in shortIdx) { buf.putInt(id); buf.putInt(best) }
    for (e in edgeRecs) { buf.putInt(e.targetId); buf.putShort(e.weight.toShort()); buf.putShort(0) }
    buf.put(poolBytes)
    return buf.array().rehash()
}

private fun buildMpa1(sources: Map<String, List<Pair<String, Int>>>): ByteArray {
    val sortedSources = sources.entries.sortedWith { a, b -> compareUTF8(a.key, b.key) }
    val pool = ByteArrayOutputStream()
    val poolCache = LinkedHashMap<String, Pair<Int, Int>>()
    fun intern(s: String): Pair<Int, Int> = poolCache.getOrPut(s) {
        val bytes = s.encodeToByteArray()
        val off = pool.size()
        pool.write(bytes)
        off to bytes.size
    }

    data class SrcRec(val off: Int, val len: Int, val edgeStart: Int, val edgeCount: Int)
    data class EdgeRec(val off: Int, val len: Int, val weight: Int)

    val srcRecs = ArrayList<SrcRec>(sortedSources.size)
    val edgeRecs = ArrayList<EdgeRec>()
    for ((src, targets) in sortedSources) {
        val (so, sl) = intern(src)
        val start = edgeRecs.size
        val ordered = targets.sortedByDescending { it.second }.take(16)
        for ((tgt, weight) in ordered) {
            val (to, tl) = intern(tgt)
            edgeRecs.add(EdgeRec(to, tl, weight))
        }
        srcRecs.add(SrcRec(so, sl, start, ordered.size))
    }

    val poolBytes = pool.toByteArray()
    val totalSize = 64 + srcRecs.size * 12 + edgeRecs.size * 8 + poolBytes.size
    val buf = ByteBuffer.allocate(totalSize).order(ByteOrder.LITTLE_ENDIAN)
    buf.put("MPA1".toByteArray(Charsets.US_ASCII))
    buf.putShort(1) // format
    buf.putShort(0) // flags
    buf.putInt(totalSize)
    buf.putInt(srcRecs.size)
    buf.putInt(edgeRecs.size)
    buf.putInt(poolBytes.size)
    buf.position(64)
    for (s in srcRecs) {
        buf.putInt(s.off)
        buf.putShort(s.len.toShort())
        buf.putInt(s.edgeStart)
        buf.putShort(s.edgeCount.toShort())
    }
    for (e in edgeRecs) {
        buf.putInt(e.off)
        buf.putShort(e.len.toShort())
        buf.putShort(e.weight.toShort())
    }
    buf.put(poolBytes)
    return buf.array().rehashMpa1()
}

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

    // Test v2 op: "recommend" (matching Go wire contract: whole-file SHA-256 + decimal catalog rev)
    store.apply("select", source, 5uL)
    val domainAiBytes = buildMpy1(
        personal = false,
        revision = 1L,
        inputWords = listOf(
            BuildWord("大模型", 90000, listOf("damoxing" to "dmx")),
            BuildWord("算力", 85000, listOf("suanli" to "sl"))
        )
    )
    val domainAiPack = PinyinPack(ByteBuffer.wrap(domainAiBytes), personal = false, maxBytes = PinyinPack.DOMAIN_LIMIT)
    val domainAiWholeSha = IMEPackStore.sha256Hex(domainAiBytes)
    check(domainAiWholeSha != domainAiPack.sha)
    val domainSemiBytes = buildMpy1(
        personal = false,
        revision = 1L,
        inputWords = listOf(
            BuildWord("光刻机", 88000, listOf("guangkeji" to "gkj")),
            BuildWord("先进封装", 86000, listOf("xianjinfengzhuang" to "xjfz"))
        )
    )
    val domainSemiWholeSha = IMEPackStore.sha256Hex(domainSemiBytes)

    // Catalog rev ("2", "3") is independent of MPY1 binary header revision (1).
    val recAi = IMEPackStore.DomainRecommendation("tech-ai-dev", "2", domainAiBytes.size.toLong(), domainAiWholeSha, "https://example.com/pack-tech-ai-dev.pack")
    val recSemi = IMEPackStore.DomainRecommendation("tech-semi-ee", "3", domainSemiBytes.size.toLong(), domainSemiWholeSha, "https://example.com/pack-tech-semi-ee.pack")
    val badRec = IMEPackStore.DomainRecommendation("../escape", "1", 100L, "0".repeat(64), "https://example.com/bad.pack")
    val badUrlRec = IMEPackStore.DomainRecommendation("bad-url", "1", 100L, "0".repeat(64), "http://example.com/bad.pack")
    val badRevRec = IMEPackStore.DomainRecommendation("bad-rev", "01", 100L, "0".repeat(64), "https://example.com/bad.pack")

    // Reject stale epoch, invalid ID, non-https URL, non-canonical rev, or > 4 packs
    rejected { store.apply("recommend", source, 4uL, recommendations = listOf(recAi)) }
    rejected { store.apply("recommend", source, 5uL, recommendations = listOf(badRec)) }
    rejected { store.apply("recommend", source, 5uL, recommendations = listOf(badUrlRec)) }
    rejected { store.apply("recommend", source, 5uL, recommendations = listOf(badRevRec)) }
    rejected { store.apply("recommend", source, 5uL, recommendations = (1..5).map { i -> recAi.copy(id = "pack-$i") }) }

    store.apply("recommend", source, 5uL, recommendations = listOf(recAi, recSemi))
    check(store.recommendations() == listOf(recAi, recSemi))

    // Reject wrong sha, header-only sha, or wrong byte count
    rejected { store.installDomain(recAi.copy(sha = "f".repeat(64)), domainAiBytes) }
    rejected { store.installDomain(recAi.copy(sha = domainAiPack.sha), domainAiBytes) }
    rejected { store.installDomain(recAi.copy(bytes = domainAiBytes.size.toLong() + 1), domainAiBytes) }

    store.installDomain(recAi, domainAiBytes)
    store.installDomain(recSemi, domainSemiBytes)
    check(store.installedDomainIds() == listOf("tech-ai-dev", "tech-semi-ee"))
    check(store.readDomains().size == 2)
    check(store.domainsFingerprint().contains("tech-ai-dev"))

    // Updating recommendations prunes obsolete domain packs
    store.apply("recommend", source, 5uL, recommendations = listOf(recSemi))
    check(store.installedDomainIds() == listOf("tech-semi-ee"))
    check(!store.domainFile("tech-ai-dev").exists())
}

private fun events(decoder: PinyinDecoder) {
    val writes = mutableListOf<String>()
    var ok = true
    var overflow = false
    val s = PinyinSession({ if (ok) writes.add(it) else false }, { writes.add("DEL") }, { writes.add("ENTER") }, { overflow = true })
    fun query(limit: Int = 32) {
        val choices = if (s.composing) decoder.decode(s.raw, s.generation, s.previous, limit = limit) else decoder.next(s.previous, s.generation)
        s.accept(s.generation, choices)
    }
    fun type(keys: String, limit: Int = 32) {
        keys.forEach { s.type(it.toString()) }
        query(limit)
    }
    type("BEI'jing")
    val old = s.visible.last()
    check(s.choose(old) && s.preview == "北 jing")
    s.backspace()
    check(s.preview == "bei'jing" && !s.choose(old))
    query()
    s.choose(s.visible.last())
    s.type("a")
    // Verify anti-flash stale preservation while async decode is in flight
    check(s.stale && s.allChoices.isNotEmpty())
    s.backspace()
    check(s.preview == "北 jing")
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

    // v2: Pagination-free selection at arbitrary index (e.g., index 55 of 100 candidates while page == 0)
    type("ceshi", limit = 100)
    check(s.page == 0 && s.allChoices.size == 100)
    val target55 = s.allChoices[55]
    check(s.choose(target55) && writes.last() == target55.text)
    type("ceshi", limit = 64)
    check(s.allChoices.size == 64)
    val target39 = s.allChoices[39]
    check(s.chooseAt(39) && writes.last() == target39.text)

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

private fun testV2Engine(base: PinyinPack, personalPack: PinyinPack) {
    // 1. MPY1 40 MiB cap constants check
    check(PinyinPack.BASE_LIMIT == 40 * 1024 * 1024)
    check(PinyinPack.ENGLISH_LIMIT == 16 * 1024 * 1024)
    check(PinyinPack.DOMAIN_LIMIT == 8 * 1024 * 1024)

    // 2. limit=64 and limit=100 candidate extraction
    val plain = PinyinDecoder(base, null)
    check(plain.decode("ceshi", 1).size == 32)
    check(plain.decode("ceshi", 1, limit = 64).size == 64)
    check(plain.decode("ceshi", 1, limit = 100).size == 100)
    check(plain.decode("ceshi", 1, limit = 100).first().text == "测试511")

    // 3. MPA1 association sidecar parsing, integrity checks, and fallback to base-zh.pack
    val mpaBytes = buildMpa1(
        mapOf(
            "今天" to listOf("天气" to 980, "晚上" to 920, "下午" to 880),
            "微信" to listOf("群" to 960, "支付" to 910, "好友" to 860),
            "手机" to listOf("号" to 950, "屏幕" to 900, "电量" to 850)
        )
    )
    val assoc = AssocPack(ByteBuffer.wrap(mpaBytes))
    check(assoc.sourcesCount == 3 && assoc.edgesCount == 9)
    check(assoc.next("今天").map { it.first } == listOf("天气", "晚上", "下午"))
    check(assoc.next("微信", limit = 2).map { it.first } == listOf("群", "支付"))
    check(assoc.next("未知词").isEmpty())

    // Corrupt MPA1 magic / SHA / payload -> must be rejected
    rejected { AssocPack(ByteBuffer.wrap(mpaBytes.clone().apply { this[0] = 'X'.code.toByte() })) }
    rejected { AssocPack(ByteBuffer.wrap(mpaBytes.clone().apply { this[40] = this[40].toInt().inv().toByte() })) }
    rejected { AssocPack(ByteBuffer.wrap(mpaBytes.copyOf(mpaBytes.size - 1))) }

    // Verify AssocPack file mapping at offset
    val assocFile = Files.createTempFile("assoc-test", ".pack").toFile()
    try {
        assocFile.writeBytes(ByteArray(77) + mpaBytes + ByteArray(11))
        assocFile.inputStream().use {
            val mapped = AssocPack.map(it.channel, 77, mpaBytes.size.toLong())
            check(mapped.sha == assoc.sha && mapped.next("手机").first().first == "号")
        }
    } finally {
        assocFile.delete()
    }

    // Sidecar takes precedence when present, falls back to base-zh.pack ("北京" -> "大学") when source missing in sidecar
    val withAssoc = PinyinDecoder(base, personalPack, assoc = assoc)
    check(withAssoc.next("今天", 9).map { it.text } == listOf("天气", "晚上", "下午"))
    check(withAssoc.next("北京", 9).map { it.text } == listOf("大学"))
    val withoutAssoc = PinyinDecoder(base, personalPack, assoc = null)
    check(withoutAssoc.next("北京", 9).map { it.text } == listOf("大学"))
    check(withoutAssoc.next("今天", 9).isEmpty())

    // 4. English pack (base-en.pack) completion, spell-correction, and seamless Chinese-mode mixed input
    val enBytes = buildMpy1(
        personal = false,
        revision = 1L,
        inputWords = listOf(
            BuildWord("AI", 95000, listOf("ai" to "ai")),
            BuildWord("ChatGPT", 90000, listOf("chatgpt" to "chatgpt")),
            BuildWord("Docker", 92000, listOf("docker" to "docker")),
            BuildWord("GitHub", 98000, listOf("github" to "github")),
            BuildWord("Kubernetes", 85000, listOf("kubernetes" to "kubernetes")),
            BuildWord("OpenAI", 89000, listOf("openai" to "openai")),
            BuildWord("iPhone", 91000, listOf("iphone" to "iphone")),
            BuildWord("docking", 20000, listOf("docking" to "docking"))
        )
    )
    val enPack = PinyinPack(ByteBuffer.wrap(enBytes), personal = false, maxBytes = PinyinPack.ENGLISH_LIMIT)

    // 5. Multi-pack overlay priority: personal pinned (768) > personal (256) > domain (+64) > base (0)
    val domainBytes = buildMpy1(
        personal = false,
        revision = 1L,
        inputWords = listOf(
            BuildWord("你好啊", 50000, listOf("nihao" to "nh")),
            BuildWord("模型", 95000, listOf("moxing" to "mx")),
            BuildWord("用", 95000, listOf("yong" to "y")),
            BuildWord("光刻胶", 90000, listOf("guangkejiao" to "gkj"))
        )
    )
    val domainPack = PinyinPack(ByteBuffer.wrap(domainBytes), personal = false, maxBytes = PinyinPack.DOMAIN_LIMIT, allowAnyRevision = true)

    val multi = PinyinDecoder(base, personalPack, domains = listOf(domainPack), english = enPack, assoc = assoc)
    // Personal pinned ("泥好") still beats domain ("你好啊") which beats base ("你好")
    val nhRes = multi.decode("nihao", 7).map { it.text }
    check(nhRes.first() == "泥好") { "Expected personal pinned first, got $nhRes" }
    check(nhRes.indexOf("你好啊") in 1 until nhRes.indexOf("你好")) { "Expected domain before base, got $nhRes" }
    // Domain-only tech word hits #1
    check(multi.decode("guangkejiao", 7).first().text == "光刻胶")

    // Chinese-mode seamless English & mixed Chinese+English input
    check(multi.decode("github", 7).first().text == "GitHub")
    check(multi.decode("docker", 7).first().text == "Docker")
    check(multi.decode("aimoxing", 7).first().text == "AI模型") { "Got ${multi.decode("aimoxing", 7)}" }
    check(multi.decode("yongdocker", 7).first().text == "用Docker") { "Got ${multi.decode("yongdocker", 7)}" }
    // Protect pure Chinese words from English hijacking
    check(multi.decode("beijing", 7).first().text == "北京")

    // English-mode completion, canonical capitalization, and light edit-distance-1 spell correction
    check(multi.decodeEnglish("github", 10).first().text == "GitHub")
    check(multi.decodeEnglish("dock", 10).map { it.text }.take(2) == listOf("Docker", "docking"))
    check(multi.decodeEnglish("dokcer", 10).first().text == "Docker") // transposition
    check(multi.decodeEnglish("gihub", 10).first().text == "GitHub") // insertion/missing letter
    check(multi.decodeEnglish("foo_bar", 10).isEmpty()) // code identifier protected

    // 6. Anti-hijack (2-letter/element English + English short-key block) & Chinese fuzzy/typo recovery
    val fuzzyBaseBytes = buildMpy1(
        personal = false,
        revision = 1L,
        inputWords = listOf(
            BuildWord("地", 360000, listOf("di" to "d")),
            BuildWord("第", 4000, listOf("di" to "d")),
            BuildWord("那", 590000, listOf("na" to "n")),
            BuildWord("和", 6600000, listOf("he" to "h")),
            BuildWord("给", 590000, listOf("gei" to "g")),
            BuildWord("你", 1500000, listOf("ni" to "n")),
            BuildWord("好", 6400000, listOf("hao" to "h")),
            BuildWord("我", 5000000, listOf("wo" to "w")),
            BuildWord("应", 50000, listOf("ying" to "y")),
            BuildWord("字", 50000, listOf("zi" to "z")),
            BuildWord("到", 200000, listOf("dao" to "d")),
            BuildWord("不好", 40000, listOf("buhao" to "bh")),
            BuildWord("以", 300000, listOf("yi" to "y")),
            BuildWord("上", 500000, listOf("shang" to "s")),
            BuildWord("你好", 180000, listOf("nihao" to "nh")),
            BuildWord("我们", 1500000, listOf("women" to "wm")),
            BuildWord("什么", 400000, listOf("shenme" to "sm")),
            BuildWord("应该", 300000, listOf("yinggai" to "yg")),
            BuildWord("知道", 300000, listOf("zhidao" to "zd")),
            BuildWord("时候", 250000, listOf("shihou" to "sh")),
            BuildWord("死后", 18000, listOf("sihou" to "sh")),
            BuildWord("真的", 480000, listOf("zhende" to "zd")),
            BuildWord("不好意思", 150000, listOf("buhaoyisi" to "bhys")),
            BuildWord("可以", 1500000, listOf("keyi" to "ky")),
            BuildWord("喜欢", 260000, listOf("xihuan" to "xh")),
            BuildWord("觉得", 280000, listOf("juede" to "jd")),
            BuildWord("略", 8000, listOf("lve" to "l")),
            BuildWord("女", 50000, listOf("nv" to "n")),
            BuildWord("所以", 1700000, listOf("suoyi" to "sy")),
            BuildWord("怎么样", 150000, listOf("zenmeyang" to "zmy")),
            BuildWord("iPad Air", 1500, listOf("ipadair" to "i"))
        )
    )
    val fuzzyEnBytes = buildMpy1(
        personal = false,
        revision = 1L,
        inputWords = listOf(
            BuildWord("AI", 500000, listOf("ai" to "ai")),
            BuildWord("Docker", 500000, listOf("docker" to "docker")),
            BuildWord("GitHub", 500000, listOf("github" to "github")),
            BuildWord("di", 2000, listOf("di" to "di")),
            BuildWord("Na", 12000, listOf("na" to "na")),
            BuildWord("He", 518000, listOf("he" to "he")),
            BuildWord("he", 518000, listOf("he" to "he")),
            BuildWord("woken", 1000, listOf("woken" to "woken"))
        )
    )
    val fuzzyDec = PinyinDecoder(
        PinyinPack(ByteBuffer.wrap(fuzzyBaseBytes), false),
        null,
        english = PinyinPack(ByteBuffer.wrap(fuzzyEnBytes), false, PinyinPack.ENGLISH_LIMIT)
    )
    for ((k, first, forbid) in listOf(
        Triple("di", "地", listOf("di")),
        Triple("na", "那", listOf("Na")),
        Triple("he", "和", listOf("He", "he"))
    )) {
        val got = fuzzyDec.decode(k, 1, limit = 5).map { it.text }
        check(got.first() == first) { "Expected $first for $k, got $got" }
        for (bad in forbid) check(bad !in got) { "$k hijacked by $bad: $got" }
    }
    for ((k, want, maxIdx) in listOf(
        Triple("yingai", "应该", 0), Triple("zidao", "知道", 0), Triple("sihou", "时候", 2),
        Triple("zende", "真的", 0), Triple("zenmeyan", "怎么样", 0), Triple("shuoyi", "所以", 0),
        Triple("jvede", "觉得", 0), Triple("lue", "略", 0), Triple("nhiao", "你好", 0),
        Triple("womne", "我们", 0), Triple("shenem", "什么", 0), Triple("buhaoyis", "不好意思", 0),
        Triple("niihao", "你好", 0), Triple("kyei", "可以", 0), Triple("woken", "我们", 0),
        Triple("xihuna", "喜欢", 0), Triple("yingagi", "应该", 0), Triple("nihoa", "你好", 0),
        Triple("shenne", "什么", 0), Triple("wommen", "我们", 0)
    )) {
        val got = fuzzyDec.decode(k, 1, limit = 5)
        val idx = got.indexOfFirst { it.text == want && it.consumed == k.length }
        check(idx in 0..maxIdx) { "Fuzzy $k expected $want within #${maxIdx + 1}, got ${got.map { it.text }}" }
    }
    check(fuzzyDec.decode("nhiao", 1, limit = 5).none { "iPad" in it.text })
}

private fun testLayoutSpec() {
    // 1. KeyboardHeightPreset parsing & default contract (aligned 1:1 with iOS & Go settings)
    check(KeyboardHeightPreset.DEFAULT == KeyboardHeightPreset.STANDARD)
    check(KeyboardHeightPreset.fromPref(null) == KeyboardHeightPreset.STANDARD)
    check(KeyboardHeightPreset.fromPref("") == KeyboardHeightPreset.STANDARD)
    check(KeyboardHeightPreset.fromPref("unknown") == KeyboardHeightPreset.STANDARD)
    check(KeyboardHeightPreset.fromPref("compact") == KeyboardHeightPreset.COMPACT)
    check(KeyboardHeightPreset.fromPref("COMPACT") == KeyboardHeightPreset.COMPACT)
    check(KeyboardHeightPreset.fromPref(" standard ") == KeyboardHeightPreset.STANDARD)
    check(KeyboardHeightPreset.fromPref("tall") == KeyboardHeightPreset.TALL)
    check(KeyboardHeightPreset.fromPref("extra") == KeyboardHeightPreset.EXTRA)
    check(KeyboardHeightPreset.values().map { it.prefValue } == listOf("compact", "standard", "tall", "extra"))

    // 2. Exact 4-level portrait & landscape dp geometry + secure collapse / autofill expand
    data class HeightExpectation(
        val preset: KeyboardHeightPreset,
        val pStrip: Int,
        val pBody: Int,
        val pTotal: Int,
        val lStrip: Int,
        val lBody: Int,
        val lTotal: Int
    )
    val expectations = listOf(
        HeightExpectation(KeyboardHeightPreset.COMPACT, 44, 222, 266, 38, 170, 208),
        HeightExpectation(KeyboardHeightPreset.STANDARD, 48, 248, 296, 38, 182, 220),
        HeightExpectation(KeyboardHeightPreset.TALL, 48, 272, 320, 38, 194, 232),
        HeightExpectation(KeyboardHeightPreset.EXTRA, 48, 296, 344, 38, 206, 244)
    )
    for (exp in expectations) {
        val p = exp.preset
        check(p.portraitTopStripDp == exp.pStrip && p.portraitBodyDp == exp.pBody && p.portraitTotalDp == exp.pTotal) {
            "Portrait mismatch for $p"
        }
        check(p.landscapeTopStripDp == exp.lStrip && p.landscapeBodyDp == exp.lBody && p.landscapeTotalDp == exp.lTotal) {
            "Landscape mismatch for $p"
        }
        check(IMELayoutSpec.topStripDp(landscape = false, preset = p) == exp.pStrip)
        check(IMELayoutSpec.bodyDp(landscape = false, preset = p) == exp.pBody)
        check(IMELayoutSpec.totalDp(landscape = false, secure = false, preset = p) == exp.pTotal)
        check(IMELayoutSpec.totalDp(landscape = false, secure = false, hasInlineAutofill = true, preset = p) == exp.pTotal)
        check(IMELayoutSpec.totalDp(landscape = false, secure = true, hasInlineAutofill = false, preset = p) == exp.pBody)
        check(IMELayoutSpec.totalDp(landscape = false, secure = true, hasInlineAutofill = true, preset = p) == exp.pTotal)

        check(IMELayoutSpec.topStripDp(landscape = true, preset = p) == exp.lStrip)
        check(IMELayoutSpec.bodyDp(landscape = true, preset = p) == exp.lBody)
        check(IMELayoutSpec.totalDp(landscape = true, secure = false, preset = p) == exp.lTotal)
        check(IMELayoutSpec.totalDp(landscape = true, secure = false, hasInlineAutofill = true, preset = p) == exp.lTotal)
        check(IMELayoutSpec.totalDp(landscape = true, secure = true, hasInlineAutofill = false, preset = p) == exp.lBody)
        check(IMELayoutSpec.totalDp(landscape = true, secure = true, hasInlineAutofill = true, preset = p) == exp.lTotal)

        // TopStrip breathing top padding (4..6dp in portrait) and spacious vertical row spacing
        check(IMELayoutSpec.topStripTopPadDp(landscape = false, preset = p) in 4..6)
        check(IMELayoutSpec.keyRowDp(landscape = false, preset = p) * 4 + IMELayoutSpec.bodyBottomPadDp(landscape = false, preset = p) == exp.pBody)
        check(IMELayoutSpec.keyRowDp(landscape = true, preset = p) * 4 + IMELayoutSpec.bodyBottomPadDp(landscape = true, preset = p) == exp.lBody)
    }

    // Standard default checks (omitting preset parameter resolves to STANDARD)
    check(IMELayoutSpec.topStripDp(landscape = false) == 48)
    check(IMELayoutSpec.bodyDp(landscape = false) == 248)
    check(IMELayoutSpec.totalDp(landscape = false, secure = false) == 296)
    check(IMELayoutSpec.totalDp(landscape = false, secure = false, hasInlineAutofill = true) == 296)
    check(IMELayoutSpec.totalDp(landscape = false, secure = true, hasInlineAutofill = false) == 248)
    check(IMELayoutSpec.totalDp(landscape = false, secure = true, hasInlineAutofill = true) == 296)
    check(IMELayoutSpec.shouldCollapseTopStrip(secure = true, hasInlineAutofill = false))
    check(!IMELayoutSpec.shouldCollapseTopStrip(secure = true, hasInlineAutofill = true))
    check(!IMELayoutSpec.shouldCollapseTopStrip(secure = false, hasInlineAutofill = false))
    check(!IMELayoutSpec.shouldCollapseTopStrip(secure = false, hasInlineAutofill = true))

    check(IMELayoutSpec.topStripDp(landscape = true) == 38)
    check(IMELayoutSpec.bodyDp(landscape = true) == 182)
    check(IMELayoutSpec.totalDp(landscape = true, secure = false) == 220)
    check(IMELayoutSpec.totalDp(landscape = true, secure = false, hasInlineAutofill = true) == 220)
    check(IMELayoutSpec.totalDp(landscape = true, secure = true, hasInlineAutofill = false) == 182)
    check(IMELayoutSpec.totalDp(landscape = true, secure = true, hasInlineAutofill = true) == 220)

    // Verify breathing rhythm: standard row gap is 9..10dp and monotonically expands across presets
    val standardRowGapDp = IMELayoutSpec.keyVerticalInsetDp(landscape = false, preset = KeyboardHeightPreset.STANDARD) * 2f
    check(standardRowGapDp in 9.0f..10.0f) { "Expected standard row gap in 9..10dp, got $standardRowGapDp" }
    check(
        IMELayoutSpec.keyVerticalInsetDp(false, KeyboardHeightPreset.COMPACT) <
            IMELayoutSpec.keyVerticalInsetDp(false, KeyboardHeightPreset.STANDARD) &&
            IMELayoutSpec.keyVerticalInsetDp(false, KeyboardHeightPreset.STANDARD) <
            IMELayoutSpec.keyVerticalInsetDp(false, KeyboardHeightPreset.TALL) &&
            IMELayoutSpec.keyVerticalInsetDp(false, KeyboardHeightPreset.TALL) <
            IMELayoutSpec.keyVerticalInsetDp(false, KeyboardHeightPreset.EXTRA)
    )
    check(IMELayoutSpec.KEYBOARD_TOP_CORNER_RADIUS_DP in 8..16)

    // Inline Autofill chip spec geometry
    check(IMELayoutSpec.inlineChipHeightDp(landscape = false) == 34)
    check(IMELayoutSpec.inlineChipHeightDp(landscape = true) == 28)
    check(IMELayoutSpec.INLINE_CHIP_MIN_WIDTH_DP == 68)
    check(IMELayoutSpec.INLINE_MAX_SUGGESTION_COUNT == 6)

    // Verify exact pixel decomposition across screen densities and all 4 presets (including OnePlus 7 Pro 420dpi = 2.625)
    for (preset in KeyboardHeightPreset.values()) {
        for (density in listOf(1.0f, 1.5f, 2.0f, 2.625f, 2.75f, 3.0f, 3.5f)) {
            for (landscape in listOf(false, true)) {
                val top = IMELayoutSpec.topStripHeightPx(landscape, density, preset)
                val body = IMELayoutSpec.bodyHeightPx(landscape, density, preset)
                val normal = IMELayoutSpec.totalHeightPx(landscape, secure = false, density = density, preset = preset)
                val secureCollapsed = IMELayoutSpec.totalHeightPx(landscape, secure = true, density = density, hasInlineAutofill = false, preset = preset)
                val secureAutofill = IMELayoutSpec.totalHeightPx(landscape, secure = true, density = density, hasInlineAutofill = true, preset = preset)
                check(normal == top + body) { "preset=$preset density=$density landscape=$landscape: $normal != $top + $body" }
                check(secureCollapsed == body) { "preset=$preset density=$density landscape=$landscape: $secureCollapsed != $body" }
                check(secureAutofill == top + body) { "preset=$preset density=$density landscape=$landscape: $secureAutofill != $top + $body" }
                check(normal - secureCollapsed == top) { "preset=$preset density=$density landscape=$landscape: collapse delta != $top" }
                check(secureAutofill - secureCollapsed == top) { "preset=$preset density=$density landscape=$landscape: autofill expand delta != $top" }

                val chipH = IMELayoutSpec.inlineChipHeightPx(landscape, density)
                val innerTop = top - IMELayoutSpec.dpToPx(IMELayoutSpec.topStripTopPadDp(landscape, preset), density)
                check(chipH in 1 until innerTop) { "chip height $chipH must fit inside TopStrip inner height $innerTop" }
                val minW = IMELayoutSpec.inlineChipMinWidthPx(density)
                val screenW = IMELayoutSpec.dpToPx(if (landscape) 800 else 412, density)
                val maxNormal = IMELayoutSpec.inlineChipMaxWidthPx(screenW, secure = false, density = density)
                val maxSecure = IMELayoutSpec.inlineChipMaxWidthPx(screenW, secure = true, density = density)
                check(maxNormal in minW until screenW)
                check(maxSecure in maxNormal until screenW)
                // Narrow-screen lower clamp guard: max width is never < min width
                check(IMELayoutSpec.inlineChipMaxWidthPx(screenWidthPx = 100, secure = false, density = density) == minW)
            }
        }
    }

    // Regression guard: AT_MOST(screenHeight) MUST return locked keyboard height, never full screen height
    val modeUnspecified = 0
    val modeExactly = 1 shl 30
    val modeAtMost = 2 shl 30
    val op7StandardPx = IMELayoutSpec.totalHeightPx(landscape = false, secure = false, density = 2.625f)
    val op7StandardSecureCollapsedPx = IMELayoutSpec.totalHeightPx(landscape = false, secure = true, density = 2.625f, hasInlineAutofill = false)
    val op7StandardSecureAutofillPx = IMELayoutSpec.totalHeightPx(landscape = false, secure = true, density = 2.625f, hasInlineAutofill = true)
    check(op7StandardPx == 777) { "Expected 777px (126 + 651) for STANDARD at 420dpi, got $op7StandardPx" }
    check(op7StandardSecureCollapsedPx == 651) { "Expected 651px collapsed secure height for STANDARD at 420dpi, got $op7StandardSecureCollapsedPx" }
    check(op7StandardSecureAutofillPx == 777) { "Expected 777px expanded secure+autofill height for STANDARD at 420dpi, got $op7StandardSecureAutofillPx" }
    check(IMELayoutSpec.totalHeightPx(landscape = false, secure = false, density = 2.625f, preset = KeyboardHeightPreset.COMPACT) == 699)
    check(IMELayoutSpec.totalHeightPx(landscape = false, secure = false, density = 2.625f, preset = KeyboardHeightPreset.TALL) == 840)
    check(IMELayoutSpec.totalHeightPx(landscape = false, secure = false, density = 2.625f, preset = KeyboardHeightPreset.EXTRA) == 903)

    check(IMELayoutSpec.resolveHeightMeasureSpec(op7StandardPx, modeAtMost, 2203, modeExactly, modeAtMost) == op7StandardPx)
    check(IMELayoutSpec.resolveHeightMeasureSpec(op7StandardSecureCollapsedPx, modeAtMost, 2203, modeExactly, modeAtMost) == op7StandardSecureCollapsedPx)
    check(IMELayoutSpec.resolveHeightMeasureSpec(op7StandardSecureAutofillPx, modeAtMost, 2203, modeExactly, modeAtMost) == op7StandardSecureAutofillPx)
    check(IMELayoutSpec.resolveHeightMeasureSpec(op7StandardPx, modeUnspecified, 0, modeExactly, modeAtMost) == op7StandardPx)
    check(IMELayoutSpec.resolveHeightMeasureSpec(op7StandardPx, modeAtMost, 400, modeExactly, modeAtMost) == 400)
    check(IMELayoutSpec.resolveHeightMeasureSpec(op7StandardPx, modeExactly, op7StandardPx, modeExactly, modeAtMost) == op7StandardPx)

    // Insets math: wrap-content window (with nav bar below keyboard) vs fullscreen decor window vs defensive clamp
    check(IMELayoutSpec.computeContentTopInset(decorHeightPx = 840, keyboardTopInWindowPx = 0, keyboardMeasuredHeightPx = 777, expectedHeightPx = 777) == 0)
    check(IMELayoutSpec.computeContentTopInset(decorHeightPx = 714, keyboardTopInWindowPx = 0, keyboardMeasuredHeightPx = 651, expectedHeightPx = 651) == 0)
    check(IMELayoutSpec.computeContentTopInset(decorHeightPx = 2203, keyboardTopInWindowPx = 1363, keyboardMeasuredHeightPx = 777, expectedHeightPx = 777) == 1363)
    check(IMELayoutSpec.computeContentTopInset(decorHeightPx = 2203, keyboardTopInWindowPx = 1489, keyboardMeasuredHeightPx = 651, expectedHeightPx = 651) == 1489)
    check(IMELayoutSpec.computeContentTopInset(decorHeightPx = 2203, keyboardTopInWindowPx = 0, keyboardMeasuredHeightPx = 2203, expectedHeightPx = 777) == 1426)

    // Outer imeRoot holds navBottomPx padding so keyboard.height stays kbH and TopStrip is never clipped
    val meizuKbH = IMELayoutSpec.totalHeightPx(landscape = false, secure = false, density = 2.15f)
    check(meizuKbH == 636)
    val meizuGestureNav = 54
    val meizuThreeBtnNav = 103
    check(IMELayoutSpec.computeContentTopInset(decorHeightPx = meizuKbH + meizuGestureNav, keyboardTopInWindowPx = 0, keyboardMeasuredHeightPx = meizuKbH, expectedHeightPx = meizuKbH) == 0)
    check(IMELayoutSpec.computeContentTopInset(decorHeightPx = meizuKbH + meizuThreeBtnNav, keyboardTopInWindowPx = 0, keyboardMeasuredHeightPx = meizuKbH, expectedHeightPx = meizuKbH) == 0)
    check(IMELayoutSpec.computeContentTopInset(decorHeightPx = 2128, keyboardTopInWindowPx = 2128 - meizuKbH - meizuThreeBtnNav, keyboardMeasuredHeightPx = meizuKbH, expectedHeightPx = meizuKbH) == 2128 - meizuKbH - meizuThreeBtnNav)
    // Regression contrast: inflating keyboardMeasuredHeightPx with navBottomPx would shift inset down and clip TopStrip
    check(IMELayoutSpec.computeContentTopInset(decorHeightPx = meizuKbH + meizuThreeBtnNav, keyboardTopInWindowPx = 0, keyboardMeasuredHeightPx = meizuKbH + meizuThreeBtnNav, expectedHeightPx = meizuKbH) == meizuThreeBtnNav)

    // resolveImeInsets: gesture bar, 3-button bar, landscape side nav + cutout, zero, negative clamp
    check(IMELayoutSpec.resolveImeInsets(0, 0, 0, 0, 0, 0) == ImeInsets(0, 0, 0))
    check(IMELayoutSpec.resolveImeInsets(0, 0, 54, 0, 0, 0) == ImeInsets(0, 0, 54))
    check(IMELayoutSpec.resolveImeInsets(0, 0, 126, 0, 0, 0) == ImeInsets(0, 0, 126))
    check(IMELayoutSpec.resolveImeInsets(126, 0, 0, 92, 32, 24) == ImeInsets(126, 32, 24))
    check(IMELayoutSpec.resolveImeInsets(0, 126, 0, 88, 60, 0) == ImeInsets(88, 126, 0))
    check(IMELayoutSpec.resolveImeInsets(-5, -1, -10, -2, -3, -4) == ImeInsets(0, 0, 0))

    // resolveStandaloneImeInsets: standalone system IME bottom chin protection for gesture-nav OEMs
    check(IMELayoutSpec.STANDALONE_MIN_BOTTOM_CHIN_DP == 48f)
    // 1) Gesture-nav OEM (nav=0, consumed=0) in portrait -> pads exact 48dp chin
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 0,
            navIgnoringVisBottomPx = 0,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 0, mandatoryGestureBottomPx = 0,
            consumedByHostBottomPx = 0, isLandscape = false, density = 2.625f
        ) == ImeInsets(0, 0, 126) // 48 * 2.625 = 126px
    )
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 0,
            navIgnoringVisBottomPx = 0,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 0, mandatoryGestureBottomPx = 0,
            consumedByHostBottomPx = 0, isLandscape = false, density = 2.15f
        ) == ImeInsets(0, 0, 103) // (48 * 2.15).roundToInt() = 103px
    )
    // 2) 3-button nav (nav=48dp, consumed=0) in portrait -> stays 48dp (no double padding)
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 126,
            navIgnoringVisBottomPx = 126,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 126, mandatoryGestureBottomPx = 126,
            consumedByHostBottomPx = 0, isLandscape = false, density = 2.625f
        ) == ImeInsets(0, 0, 126)
    )
    // 3) Pixel/AOSP system-drawn IME nav bar (consumed=48dp, nav=0) -> returns 0 (no double padding)
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 0,
            navIgnoringVisBottomPx = 0,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 0, mandatoryGestureBottomPx = 0,
            consumedByHostBottomPx = 126, isLandscape = false, density = 2.625f
        ) == ImeInsets(0, 0, 0)
    )
    // 4) Partial OEM offset (consumed=23dp, nav=0) -> tops up exact 25dp delta (total 48dp)
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 0,
            navIgnoringVisBottomPx = 0,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 0, mandatoryGestureBottomPx = 0,
            consumedByHostBottomPx = 46, isLandscape = false, density = 2.0f
        ) == ImeInsets(0, 0, 50) // 46 + 50 = 96px (48dp)
    )
    // Partial host offset + small rawBottom still below 48dp -> tops up remaining delta
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 20,
            navIgnoringVisBottomPx = 0,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 0, mandatoryGestureBottomPx = 0,
            consumedByHostBottomPx = 40, isLandscape = false, density = 2.0f
        ) == ImeInsets(0, 0, 56) // 40 + 56 = 96px (48dp)
    )
    // Larger rawBottom (> 48dp) is preserved without shrinking
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 150,
            navIgnoringVisBottomPx = 0,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 0, mandatoryGestureBottomPx = 0,
            consumedByHostBottomPx = 0, isLandscape = false, density = 2.625f
        ) == ImeInsets(0, 0, 150)
    )
    // 5) Landscape (nav=0, consumed=0) -> returns 0 (never wastes vertical viewport)
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 0,
            navIgnoringVisBottomPx = 0,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 0, mandatoryGestureBottomPx = 0,
            consumedByHostBottomPx = 0, isLandscape = true, density = 2.625f
        ) == ImeInsets(0, 0, 0)
    )
    // Landscape still respects rawBottom and left/right nav + cutout insets
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 126, navRightPx = 0, navBottomPx = 0,
            navIgnoringVisBottomPx = 0,
            cutoutLeftPx = 88, cutoutRightPx = 40, cutoutBottomPx = 12,
            tappableBottomPx = 0, mandatoryGestureBottomPx = 56,
            consumedByHostBottomPx = 0, isLandscape = true, density = 2.625f
        ) == ImeInsets(126, 40, 56)
    )
    // 6) mandatoryGesture / tappable / navIgnoringVis each feed rawBottom
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 0,
            navIgnoringVisBottomPx = 0,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 0, mandatoryGestureBottomPx = 140,
            consumedByHostBottomPx = 0, isLandscape = false, density = 2.625f
        ) == ImeInsets(0, 0, 140)
    )
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 0,
            navIgnoringVisBottomPx = 0,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 144, mandatoryGestureBottomPx = 0,
            consumedByHostBottomPx = 0, isLandscape = false, density = 2.625f
        ) == ImeInsets(0, 0, 144)
    )
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = 0, navRightPx = 0, navBottomPx = 0,
            navIgnoringVisBottomPx = 148,
            cutoutLeftPx = 0, cutoutRightPx = 0, cutoutBottomPx = 0,
            tappableBottomPx = 0, mandatoryGestureBottomPx = 0,
            consumedByHostBottomPx = 0, isLandscape = false, density = 2.625f
        ) == ImeInsets(0, 0, 148)
    )
    // Negative values and low/zero density clamp safely
    check(
        IMELayoutSpec.resolveStandaloneImeInsets(
            navLeftPx = -5, navRightPx = -2, navBottomPx = -10,
            navIgnoringVisBottomPx = -1,
            cutoutLeftPx = -3, cutoutRightPx = -4, cutoutBottomPx = -6,
            tappableBottomPx = -7, mandatoryGestureBottomPx = -8,
            consumedByHostBottomPx = -20, isLandscape = false, density = 0f
        ) == ImeInsets(0, 0, 48)
    )
    // Re-check shared resolveImeInsets remains completely unchanged (protects EmbeddedKeyboardController)
    check(IMELayoutSpec.resolveImeInsets(0, 0, 0, 0, 0, 0) == ImeInsets(0, 0, 0))
    check(IMELayoutSpec.PORTRAIT_BODY_BOTTOM_PAD_DP == 8)

    // System gesture exclusion rects: strictly <= 200dp per edge, bottom-anchored covering rows 3/2/1
    for (density in listOf(1.0f, 1.5f, 2.0f, 2.15f, 2.625f, 2.749f, 3.0f, 3.5f)) {
        val w = IMELayoutSpec.dpToPx(424, density)
        val portraitBodyH = IMELayoutSpec.bodyHeightPx(landscape = false, density = density, preset = KeyboardHeightPreset.STANDARD)
        val pRects = IMELayoutSpec.computeSystemGestureExclusionRects(w, portraitBodyH, density)
        check(pRects.size == 2)
        val left = pRects[0]
        val right = pRects[1]
        check(left.left == 0 && left.right == IMELayoutSpec.dpToPx(48, density) && left.bottom == portraitBodyH)
        check(right.right == w && right.left == w - IMELayoutSpec.dpToPx(48, density) && right.bottom == portraitBodyH)
        check(left.top == right.top && left.top >= 0)
        val maxAllowedPx = (IMELayoutSpec.SYSTEM_GESTURE_EXCLUSION_MAX_HEIGHT_DP * density).toInt()
        check((left.bottom - left.top) <= maxAllowedPx) { "density=$density exceeded 200dp: ${left.bottom - left.top} > $maxAllowedPx" }
        check((right.bottom - right.top) <= maxAllowedPx)
        // Must cover rows 3, 2, and 1 (180dp + 8dp bottom pad = 188dp from bottom)
        val row1Top = IMELayoutSpec.dpToPx(60, density)
        check(left.top <= row1Top) { "density=$density top=${left.top} missed row 1 ($row1Top)" }

        // Landscape body height (182dp < 200dp) covers full height without exceeding 200dp
        val landBodyH = IMELayoutSpec.bodyHeightPx(landscape = true, density = density, preset = KeyboardHeightPreset.STANDARD)
        val lRects = IMELayoutSpec.computeSystemGestureExclusionRects(w, landBodyH, density)
        check(lRects.size == 2 && lRects[0].top == 0 && lRects[0].bottom == landBodyH)
        check((lRects[0].bottom - lRects[0].top) <= maxAllowedPx)
    }
    // Narrow screen clamps edge width so left and right never overlap
    val narrowRects = IMELayoutSpec.computeSystemGestureExclusionRects(widthPx = 120, heightPx = 300, density = 2.0f)
    check(narrowRects.size == 2 && narrowRects[0].right <= narrowRects[1].left)
    check(IMELayoutSpec.computeSystemGestureExclusionRects(0, 300, 2.0f).isEmpty())
    check(IMELayoutSpec.computeSystemGestureExclusionRects(300, 0, 2.0f).isEmpty())

    // Zero-silent-drop bottom-row switch guard & hit-precision unit tests
    testKeyboardHitPrecision()
    testTouchGrid()
    testConcurrentTouches()
}

private fun testKeyboardHitPrecision() {
    // 1. Multi-touch ownership (EmbeddedKeyboardController.ownsTouch pure helpers)
    val kbLeft = 0f
    val kbTop = 1600f
    val kbRight = 1080f
    val kbBottom = 2400f
    // Pointer 0 outside (desktop), Pointer 1 inside keyboard -> true
    check(
        IMELayoutSpec.containsAnyPointer(
            rectLeft = kbLeft, rectTop = kbTop, rectRight = kbRight, rectBottom = kbBottom,
            actionIndex = 1,
            pointerXs = floatArrayOf(540f, 300f),
            pointerYs = floatArrayOf(800f, 1900f),
            pointerCount = 2
        )
    )
    // Pointer 0 inside keyboard, Pointer 1 outside -> true
    check(
        IMELayoutSpec.containsAnyPointer(
            rectLeft = kbLeft, rectTop = kbTop, rectRight = kbRight, rectBottom = kbBottom,
            actionIndex = 1,
            pointerXs = floatArrayOf(300f, 540f),
            pointerYs = floatArrayOf(1900f, 800f),
            pointerCount = 2
        )
    )
    // All pointers outside (desktop 2-finger pinch/pan) -> false
    check(
        !IMELayoutSpec.containsAnyPointer(
            rectLeft = kbLeft, rectTop = kbTop, rectRight = kbRight, rectBottom = kbBottom,
            actionIndex = 1,
            pointerXs = floatArrayOf(200f, 800f),
            pointerYs = floatArrayOf(500f, 1200f),
            pointerCount = 2
        )
    )
    // Single pointer outside / inside / exact boundary checks
    check(!IMELayoutSpec.containsAnyPointer(kbLeft, kbTop, kbRight, kbBottom, 0, floatArrayOf(540f), floatArrayOf(1599.9f), 1))
    check(IMELayoutSpec.containsAnyPointer(kbLeft, kbTop, kbRight, kbBottom, 0, floatArrayOf(540f), floatArrayOf(1600f), 1))
    check(!IMELayoutSpec.containsAnyPointer(kbLeft, kbTop, kbRight, kbBottom, 0, floatArrayOf(540f), floatArrayOf(2400f), 1))
    check(!IMELayoutSpec.containsAnyPointer(kbLeft, kbTop, kbRight, kbBottom, 0, floatArrayOf(), floatArrayOf(), 0))
    // Pre-API-29 fallback coordinate formula: raw0 - local0 + localI
    check(IMELayoutSpec.computeRawPointerCoord(raw0 = 250f, local0 = 200f, localI = 600f) == 650f)
    check(IMELayoutSpec.computeRawPointerCoord(raw0 = 100f, local0 = 80f, localI = 1800f) == 1820f)

    // 2. Zero Silent Drop for bottom-row 123 / 中英 switch keys
    check(IMEKeyboardLayoutSpec.FAST_TYPING_SWITCH_REDIRECT_MS == 70L)
    val switchVisualTop = 184.75f * 3f
    // Keycap face taps (y >= visualTop) ALWAYS fire immediately even at 10ms / 0ms while composing
    check(!IMEKeyboardLayoutSpec.shouldRedirectFastTypingSwitchToRow2(elapsedSinceLetterMs = 10L, composing = true, y = switchVisualTop, visualTop = switchVisualTop))
    check(!IMEKeyboardLayoutSpec.shouldRedirectFastTypingSwitchToRow2(elapsedSinceLetterMs = 0L, composing = true, y = switchVisualTop + 20f, visualTop = switchVisualTop))
    check(!IMEKeyboardLayoutSpec.shouldRedirectFastTypingSwitchToRow2(elapsedSinceLetterMs = 40L, composing = false, y = switchVisualTop - 5f, visualTop = switchVisualTop))
    // Composing + 40ms + strictly above visualTop (top visual gap) -> redirect to Row 2
    check(IMEKeyboardLayoutSpec.shouldRedirectFastTypingSwitchToRow2(elapsedSinceLetterMs = 40L, composing = true, y = switchVisualTop - 1f, visualTop = switchVisualTop))
    check(IMEKeyboardLayoutSpec.shouldRedirectFastTypingSwitchToRow2(elapsedSinceLetterMs = 69L, composing = true, y = switchVisualTop - 0.1f, visualTop = switchVisualTop))
    // At or past 70ms -> do not redirect
    check(!IMEKeyboardLayoutSpec.shouldRedirectFastTypingSwitchToRow2(elapsedSinceLetterMs = 70L, composing = true, y = switchVisualTop - 5f, visualTop = switchVisualTop))
    check(!IMEKeyboardLayoutSpec.shouldRedirectFastTypingSwitchToRow2(elapsedSinceLetterMs = -1L, composing = true, y = switchVisualTop - 5f, visualTop = switchVisualTop))

    // 3. Character-key ACTION_MOVE hysteresis / deadband + 24dp side cancel
    check(IMEKeyboardLayoutSpec.CHAR_CANCEL_SIDE_DP == 24f)
    val density = 3f
    val keyW = 34f * density // deadband = max(8dp, 34dp * 0.24 = 8.16dp) = 24.48px
    // Small micro-roll within deadband (4dp) stays locked even if next key is much closer
    check(
        !IMEKeyboardLayoutSpec.shouldRetargetCharacterKey(
            stillOnStartKey = true,
            downX = 100f, downY = 100f,
            curX = 112f, curY = 100f,
            startKeyWidthPx = keyW,
            currentCenterX = 80f, currentCenterY = 100f,
            nextCenterX = 112f, nextCenterY = 100f,
            density = density
        )
    )
    // Moved past deadband (12dp) but next center is only 1dp closer (< 3dp advantage) -> stay locked (anti-jitter)
    check(
        !IMEKeyboardLayoutSpec.shouldRetargetCharacterKey(
            stillOnStartKey = true,
            downX = 100f, downY = 100f,
            curX = 136f, curY = 100f,
            startKeyWidthPx = keyW,
            currentCenterX = 100f, currentCenterY = 100f,
            nextCenterX = 169f, nextCenterY = 100f, // curDist=36px (12dp), nextDist=33px (11dp), advantage=1dp
            density = density
        )
    )
    // Moved past deadband (15dp) AND next center is > 3dp closer -> retarget allowed
    check(
        IMEKeyboardLayoutSpec.shouldRetargetCharacterKey(
            stillOnStartKey = true,
            downX = 100f, downY = 100f,
            curX = 145f, curY = 100f,
            startKeyWidthPx = keyW,
            currentCenterX = 100f, currentCenterY = 100f,
            nextCenterX = 169f, nextCenterY = 100f, // curDist=45px (15dp), nextDist=24px (8dp), advantage=7dp
            density = density
        )
    )
    // Continuous slide after leaving start key still enforces 3dp center advantage
    check(
        !IMEKeyboardLayoutSpec.shouldRetargetCharacterKey(
            stillOnStartKey = false,
            downX = 0f, downY = 0f,
            curX = 152f, curY = 100f,
            startKeyWidthPx = keyW,
            currentCenterX = 100f, currentCenterY = 100f, // 52px
            nextCenterX = 198f, nextCenterY = 100f,    // 46px (diff=6px = 2dp < 3dp)
            density = density
        )
    )
    check(
        IMEKeyboardLayoutSpec.shouldRetargetCharacterKey(
            stillOnStartKey = false,
            downX = 0f, downY = 0f,
            curX = 156f, curY = 100f,
            startKeyWidthPx = keyW,
            currentCenterX = 100f, currentCenterY = 100f, // 56px
            nextCenterX = 198f, nextCenterY = 100f,    // 42px (diff=14px = 4.67dp > 3dp)
            density = density
        )
    )

    // 4. Row 2 left-letter expansion protects Chinese composing apostrophe `'`
    check(IMEKeyboardLayoutSpec.shouldExpandRow2LeftLetter(leftIsControl = true, leftIsApostrophe = false))
    check(!IMEKeyboardLayoutSpec.shouldExpandRow2LeftLetter(leftIsControl = true, leftIsApostrophe = true))
    check(!IMEKeyboardLayoutSpec.shouldExpandRow2LeftLetter(leftIsControl = false, leftIsApostrophe = false))

    // 5. Full-screen bottom chin narrow-band snapping (0..12dp portrait only)
    val chinPx = IMELayoutSpec.dpToPx(48, density)
    val imeKbBottom = 296f * density
    check(IMELayoutSpec.shouldSnapBottomChinTouch(isLandscape = false, paddingBottomPx = chinPx, keyboardBottomPx = imeKbBottom, touchY = imeKbBottom, density = density))
    check(IMELayoutSpec.shouldSnapBottomChinTouch(isLandscape = false, paddingBottomPx = chinPx, keyboardBottomPx = imeKbBottom, touchY = imeKbBottom + 12f * density, density = density))
    check(!IMELayoutSpec.shouldSnapBottomChinTouch(isLandscape = false, paddingBottomPx = chinPx, keyboardBottomPx = imeKbBottom, touchY = imeKbBottom + 12.5f * density, density = density))
    check(!IMELayoutSpec.shouldSnapBottomChinTouch(isLandscape = false, paddingBottomPx = chinPx, keyboardBottomPx = imeKbBottom, touchY = imeKbBottom + 36f * density, density = density))
    check(!IMELayoutSpec.shouldSnapBottomChinTouch(isLandscape = true, paddingBottomPx = chinPx, keyboardBottomPx = imeKbBottom, touchY = imeKbBottom + 4f * density, density = density))
    check(!IMELayoutSpec.shouldSnapBottomChinTouch(isLandscape = false, paddingBottomPx = 0, keyboardBottomPx = imeKbBottom, touchY = imeKbBottom + 4f * density, density = density))

    // 6. Pinyin continuation table, thumb Y bias, 2D rect distance & gap weighting
    check(PinyinContinuationSpec.SYLLABLE_COUNT == 416)
    check(IMEKeyboardLayoutSpec.THUMB_Y_BIAS_DP == -2.0f)
    check(IMEKeyboardLayoutSpec.PINYIN_GAP_BIAS_DP == 4.5f)
    check(IMEKeyboardLayoutSpec.distanceToRect(5f, 5f, 0f, 0f, 10f, 10f) == 0f)
    check(IMEKeyboardLayoutSpec.distanceToRect(13f, 14f, 0f, 0f, 10f, 10f) == 5f)

    // New syllable start excludes i / u / v
    for (badStart in listOf('i', 'u', 'v')) {
        check(!PinyinContinuationSpec.canContinue("", badStart)) { "New syllable must not start with $badStart" }
        check(!PinyinContinuationSpec.canContinue("ni'", badStart)) { "Post-apostrophe must not start with $badStart" }
    }
    for (goodStart in listOf('a', 'e', 'o', 'n', 'y', 'w', 'z', 's', 'c')) {
        check(PinyinContinuationSpec.canContinue("", goodStart)) { "Expected valid start $goodStart" }
    }
    // `zh` -> a/e/i/o/u legal; s/d/k/l illegal
    for (ok in listOf('a', 'e', 'i', 'o', 'u')) {
        check(PinyinContinuationSpec.canContinue("zh", ok)) { "Expected zh+$ok legal" }
    }
    for (bad in listOf('s', 'd', 'k', 'l', 'z')) {
        check(!PinyinContinuationSpec.canContinue("zh", bad)) { "Expected zh+$bad illegal" }
    }
    // `sh` -> i legal, k illegal
    check(PinyinContinuationSpec.canContinue("sh", 'i'))
    check(!PinyinContinuationSpec.canContinue("sh", 'k'))
    // `ni` -> u legal (niu), i illegal (no nii or i-start)
    check(PinyinContinuationSpec.canContinue("ni", 'u'))
    check(!PinyinContinuationSpec.canContinue("ni", 'i'))
    // Multi-syllable tail segmentation:
    // `zhan`+g (`zhang`), `zhan`+i (`zha`+`ni`), `nihao`+u (`ni`+`ha`+`ou`) are legal;
    // `nihao`+i/v and `niha`+u/v are illegal.
    check(PinyinContinuationSpec.canContinue("zhan", 'g'))
    check(PinyinContinuationSpec.canContinue("zhan", 'i'))
    check(!PinyinContinuationSpec.canContinue("nihao", 'i'))
    check(PinyinContinuationSpec.canContinue("nihao", 'u'))
    check(!PinyinContinuationSpec.canContinue("nihao", 'v'))
    check(!PinyinContinuationSpec.canContinue("niha", 'u'))
    check(!PinyinContinuationSpec.canContinue("niha", 'v'))
    // Invalid raw chunk returns 0 (pure geometric fallback)
    check(PinyinContinuationSpec.validContinuationMask("vvv") == 0)

    // Gap distance weighting: `zh` after a/s gap favors `a` over `s`
    val zhMask = PinyinContinuationSpec.validContinuationMask("zh")
    val aScore = IMEKeyboardLayoutSpec.effectiveGapDistance(3.0f * density, 'a', true, zhMask, density)
    val sScore = IMEKeyboardLayoutSpec.effectiveGapDistance(2.0f * density, 's', true, zhMask, density)
    check(aScore < sScore) { "Expected a ($aScore) to beat s ($sScore) after 'zh'" }
    // `sh` after i/k gap favors `i` over `k`
    val shMask = PinyinContinuationSpec.validContinuationMask("sh")
    check(
        IMEKeyboardLayoutSpec.effectiveGapDistance(3.0f * density, 'i', true, shMask, density) <
            IMEKeyboardLayoutSpec.effectiveGapDistance(2.0f * density, 'k', true, shMask, density)
    )
    // Start of syllable u/y gap favors `y` over `u`
    val startMask = PinyinContinuationSpec.validContinuationMask("")
    check(
        IMEKeyboardLayoutSpec.effectiveGapDistance(3.0f * density, 'y', true, startMask, density) <
            IMEKeyboardLayoutSpec.effectiveGapDistance(2.0f * density, 'u', true, startMask, density)
    )
    // Keycap face direct hit (0f distance) stays untouched, and English mode applies zero bias
    check(IMEKeyboardLayoutSpec.effectiveGapDistance(0f, 'i', false, startMask, density) == 0f)
    check(IMEKeyboardLayoutSpec.effectiveGapDistance(2.0f * density, 'y', false, startMask, density) == 2.0f * density)
    // Equal validity (both valid) preserves pure geometry
    check(
        IMEKeyboardLayoutSpec.effectiveGapDistance(2.0f * density, 'q', true, startMask, density) <
            IMEKeyboardLayoutSpec.effectiveGapDistance(2.5f * density, 'w', true, startMask, density)
    )
    println("Keyboard hit-precision, multi-touch, zero-silent-drop, hysteresis, chin-snap & pinyin continuation tests passed")
}

private fun testInputFieldProfile() {
    val flagDecimal = 0x00002000
    val flagSigned = 0x00001000
    val flagMultiLine = 0x00020000
    val varEmailSubject = 0x00000030
    val varDate = 0x00000010
    val varTime = 0x00000020

    // 1. Plain / normal text fields -> LETTERS, preserve preferChinese, persist toggle
    for (inputType in listOf(
        0,
        InputFieldProfile.TYPE_CLASS_TEXT,
        InputFieldProfile.TYPE_CLASS_TEXT or flagMultiLine,
        InputFieldProfile.TYPE_CLASS_TEXT or varEmailSubject
    )) {
        val p = InputFieldProfile.classify(inputType)
        check(!p.secure && !p.numericField && !p.forceAsciiEnglish && !p.disablePinyin) { "inputType=$inputType -> $p" }
        check(p.initialMode == InitialKeyboardMode.LETTERS && p.numpadVariant == null)
        check(p.effectiveChinese(preferChinese = true))
        check(!p.effectiveChinese(preferChinese = false))
        check(p.shouldPersistLanguageToggle())
    }

    // 2. Number / Phone / Datetime fields -> NUMPAD, disablePinyin, temporary English without mutating preference
    for ((inputType, expectedVariant) in listOf(
        InputFieldProfile.TYPE_CLASS_NUMBER to NumpadVariant.NUMBER,
        (InputFieldProfile.TYPE_CLASS_NUMBER or flagDecimal or flagSigned) to NumpadVariant.NUMBER,
        InputFieldProfile.TYPE_CLASS_PHONE to NumpadVariant.PHONE,
        InputFieldProfile.TYPE_CLASS_DATETIME to NumpadVariant.DATETIME,
        (InputFieldProfile.TYPE_CLASS_DATETIME or varDate) to NumpadVariant.DATETIME,
        (InputFieldProfile.TYPE_CLASS_DATETIME or varTime) to NumpadVariant.DATETIME
    )) {
        val p = InputFieldProfile.classify(inputType)
        check(!p.secure && p.numericField && p.forceAsciiEnglish && p.disablePinyin) { "inputType=$inputType -> $p" }
        check(p.initialMode == InitialKeyboardMode.NUMPAD && p.numpadVariant == expectedVariant)
        check(!p.effectiveChinese(preferChinese = true))
        check(!p.effectiveChinese(preferChinese = false))
        check(!p.shouldPersistLanguageToggle())
    }

    // 3. Numeric PIN password -> BOTH secure AND NUMPAD
    val numPin = InputFieldProfile.classify(
        InputFieldProfile.TYPE_CLASS_NUMBER or InputFieldProfile.TYPE_NUMBER_VARIATION_PASSWORD
    )
    check(numPin.secure && numPin.numericField && numPin.disablePinyin && numPin.forceAsciiEnglish)
    check(numPin.initialMode == InitialKeyboardMode.NUMPAD && numPin.numpadVariant == NumpadVariant.NUMBER)
    check(!numPin.effectiveChinese(preferChinese = true))
    check(!numPin.shouldPersistLanguageToggle())

    // 4. Text passwords -> secure LETTERS, temporary English
    for (variation in listOf(
        InputFieldProfile.TYPE_TEXT_VARIATION_PASSWORD,
        InputFieldProfile.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD,
        InputFieldProfile.TYPE_TEXT_VARIATION_WEB_PASSWORD
    )) {
        val p = InputFieldProfile.classify(InputFieldProfile.TYPE_CLASS_TEXT or variation)
        check(p.secure && !p.numericField && p.forceAsciiEnglish && p.disablePinyin) { "var=$variation -> $p" }
        check(p.initialMode == InitialKeyboardMode.LETTERS && p.numpadVariant == null)
        check(!p.effectiveChinese(preferChinese = true))
        check(!p.shouldPersistLanguageToggle())
    }

    // 5. Email & URI fields -> LETTERS, non-secure, temporary English, non-persistent toggle
    for (variation in listOf(
        InputFieldProfile.TYPE_TEXT_VARIATION_EMAIL_ADDRESS,
        InputFieldProfile.TYPE_TEXT_VARIATION_WEB_EMAIL_ADDRESS,
        InputFieldProfile.TYPE_TEXT_VARIATION_URI
    )) {
        val p = InputFieldProfile.classify(InputFieldProfile.TYPE_CLASS_TEXT or variation)
        check(!p.secure && !p.numericField && p.forceAsciiEnglish && !p.disablePinyin) { "var=$variation -> $p" }
        check(p.initialMode == InitialKeyboardMode.LETTERS && p.numpadVariant == null)
        check(!p.effectiveChinese(preferChinese = true))
        check(!p.effectiveChinese(preferChinese = false))
        check(!p.shouldPersistLanguageToggle())
    }

    // 6. End-to-end preference preservation across field switches with PinyinSession
    var preferChinese = true
    val writes = mutableListOf<String>()
    val session = PinyinSession({ writes.add(it); true }, {}, {}, {})
    fun enterField(inputType: Int): InputFieldProfile {
        val p = InputFieldProfile.classify(inputType)
        session.reset(password = p.secure, zh = p.effectiveChinese(preferChinese))
        return p
    }
    fun manualToggle(profile: InputFieldProfile) {
        if (profile.disablePinyin) return
        if (session.toggle() && profile.shouldPersistLanguageToggle()) {
            preferChinese = session.chinese
        }
    }

    // Start in normal text (Chinese) -> Email (temp English) -> Password (temp English) -> Number (temp English) -> Normal text (restores Chinese!)
    var active = enterField(InputFieldProfile.TYPE_CLASS_TEXT)
    check(session.chinese && preferChinese)
    active = enterField(InputFieldProfile.TYPE_CLASS_TEXT or InputFieldProfile.TYPE_TEXT_VARIATION_EMAIL_ADDRESS)
    check(!session.chinese && preferChinese)
    // Even if user manually toggles in URI/Email bar, preferChinese stays intact
    manualToggle(active)
    check(session.chinese && preferChinese)
    active = enterField(InputFieldProfile.TYPE_CLASS_TEXT or InputFieldProfile.TYPE_TEXT_VARIATION_URI)
    check(!session.chinese && preferChinese)
    active = enterField(InputFieldProfile.TYPE_CLASS_TEXT or InputFieldProfile.TYPE_TEXT_VARIATION_PASSWORD)
    check(!session.chinese && session.secure && preferChinese)
    active = enterField(InputFieldProfile.TYPE_CLASS_NUMBER)
    check(!session.chinese && !session.secure && preferChinese)
    active = enterField(InputFieldProfile.TYPE_CLASS_TEXT)
    check(session.chinese && !session.secure && preferChinese)

    // User explicitly switches to English in normal text -> persisted across subsequent email/number hops
    manualToggle(active)
    check(!session.chinese && !preferChinese)
    enterField(InputFieldProfile.TYPE_CLASS_TEXT or InputFieldProfile.TYPE_TEXT_VARIATION_EMAIL_ADDRESS)
    check(!session.chinese && !preferChinese)
    enterField(InputFieldProfile.TYPE_CLASS_TEXT)
    check(!session.chinese && !preferChinese)

    // 7. OTP clipboard prompt classification & formatting (non-sensitive only)
    for (code in listOf("1234", "847291", "123 456", "123-456", "12345678")) {
        check(InputFieldProfile.isLikelyOtpCode(code)) { "Expected OTP: $code" }
    }
    for (nonCode in listOf("", "123", "123456789", "12a456", "hello", "1234-5678-9012")) {
        check(!InputFieldProfile.isLikelyOtpCode(nonCode)) { "Expected non-OTP: $nonCode" }
    }
    check(InputFieldProfile.formatClipboardPrompt(" 847291 ", numericField = true) == "📋 粘贴验证码 847291")
    check(InputFieldProfile.formatClipboardPrompt("123-456", numericField = true) == "📋 粘贴验证码 123-456")
    check(InputFieldProfile.formatClipboardPrompt("847291", numericField = false) == "📋 847291")
    check(InputFieldProfile.formatClipboardPrompt("hello world", numericField = true) == "📋 hello world")
}

private fun testClipboardLinkExtractor() {
    // 1. Real-world Chinese & global app share templates (mixed text -> !isPureUrl)
    val mixedCases = listOf(
        // 小红书
        "87 某某某发布了一篇小红书笔记，快来看吧！ 😆 abcDEF123 😆 http://xhslink.com/a/1234567890 复制本条信息，打开【小红书】App查看精彩内容！" to
            "http://xhslink.com/a/1234567890",
        "周末去哪儿玩？http://xhslink.com/o/AbCd123，复制打开小红书" to
            "http://xhslink.com/o/AbCd123",
        "看这篇笔记https://www.xiaohongshu.com/explore/65a1b2c3?xsec_token=abc_123&xsec_source=pc_feed！" to
            "https://www.xiaohongshu.com/explore/65a1b2c3?xsec_token=abc_123&xsec_source=pc_feed",
        // 抖音
        "6.82 复制打开抖音，看看【某某的作品】太好笑了 https://v.douyin.com/iRNB1234/ 02/15 d@n.qE sRe:/" to
            "https://v.douyin.com/iRNB1234/",
        "9.15 p@q.rS 05/20 看看这个视频 https://v.douyin.com/abc_XYZ-123/复制此链接，打开Dou音搜索" to
            "https://v.douyin.com/abc_XYZ-123/",
        // B站
        "【震惊！原来还可以这样】 https://b23.tv/AbCdEfG" to
            "https://b23.tv/AbCdEfG",
        "【测试视频（完整版）】https://www.bilibili.com/video/BV1xx411c7mD/?share_source=copy_web&vd_source=12345" to
            "https://www.bilibili.com/video/BV1xx411c7mD/?share_source=copy_web&vd_source=12345",
        // 淘宝
        "【淘宝】https://m.tb.cn/h.5AbCdEf?tk=1a2b3c CZ0001 「超好用手机壳」 点击链接直接打开" to
            "https://m.tb.cn/h.5AbCdEf?tk=1a2b3c",
        // 微博
        "分享@某某的微博: 今天的晚霞真好看 https://m.weibo.cn/status/1234567890?sourceType=weixin" to
            "https://m.weibo.cn/status/1234567890?sourceType=weixin",
        // 知乎
        "如何评价这件事？ - 某答主的回答 - 知乎 https://www.zhihu.com/question/12345678/answer/87654321" to
            "https://www.zhihu.com/question/12345678/answer/87654321",
        // YouTube
        "Amazing Video Title - YouTube https://youtu.be/dQw4w9WgXcQ?si=abcdef12345" to
            "https://youtu.be/dQw4w9WgXcQ?si=abcdef12345",
        // X / Twitter
        "Check this post by @user: https://x.com/user/status/1234567890123456789?s=20" to
            "https://x.com/user/status/1234567890123456789?s=20",
        // GitHub
        "Check out my repo (v2.0): https://github.com/owner/repo/pull/123#issuecomment-456" to
            "https://github.com/owner/repo/pull/123#issuecomment-456",
        // 新闻客户端
        "突发新闻：重大进展！（来源：某日报）https://news.example.com/article/2026/12/21?id=99。" to
            "https://news.example.com/article/2026/12/21?id=99"
    )
    for ((input, expectedUrl) in mixedCases) {
        val res = ClipboardLinkExtractor.extract(input)
        check(res == ExtractedLink(expectedUrl, isPureUrl = false)) {
            "Mixed share extract mismatch for [$input]: got $res, expected $expectedUrl"
        }
    }

    // 2. Trailing Chinese/English punctuation & wrapper stripping
    val wrapperCases = listOf(
        "参考（https://example.com/a）" to "https://example.com/a",
        "参考(https://example.com/a)" to "https://example.com/a",
        "【https://example.com/a】" to "https://example.com/a",
        "[https://example.com/a]" to "https://example.com/a",
        "《https://example.com/a》" to "https://example.com/a",
        "<https://example.com/a>" to "https://example.com/a",
        "列表：https://example.com/a、下一个" to "https://example.com/a",
        "请看https://example.com/a，谢谢" to "https://example.com/a",
        "详情见https://example.com/a。" to "https://example.com/a",
        "太棒了https://example.com/a！" to "https://example.com/a",
        "真的吗https://example.com/a？" to "https://example.com/a",
        "见https://example.com/a；另附说明" to "https://example.com/a",
        "链接https://example.com/a：点击打开" to "https://example.com/a",
        "“https://example.com/a”" to "https://example.com/a",
        "‘https://example.com/a’" to "https://example.com/a",
        "\"https://example.com/a\"" to "https://example.com/a",
        "'https://example.com/a'" to "https://example.com/a",
        "See https://example.com/a, then continue." to "https://example.com/a",
        "See https://example.com/a..." to "https://example.com/a",
        "Link:https://example.com/a?!" to "https://example.com/a"
    )
    for ((input, expectedUrl) in wrapperCases) {
        val res = ClipboardLinkExtractor.extract(input)
        check(res == ExtractedLink(expectedUrl, isPureUrl = false)) {
            "Wrapper strip mismatch for [$input]: got $res, expected $expectedUrl"
        }
    }

    // 3. Wikipedia & nested balanced parentheses inside URL vs unmatched outer parentheses
    val balancedCases = listOf(
        "Wikipedia: https://en.wikipedia.org/wiki/Foo_(bar)" to
            ExtractedLink("https://en.wikipedia.org/wiki/Foo_(bar)", isPureUrl = false),
        "(https://en.wikipedia.org/wiki/Foo_(bar))" to
            ExtractedLink("https://en.wikipedia.org/wiki/Foo_(bar)", isPureUrl = false),
        "[Foo](https://en.wikipedia.org/wiki/Foo_(bar))." to
            ExtractedLink("https://en.wikipedia.org/wiki/Foo_(bar)", isPureUrl = false),
        "（https://en.wikipedia.org/wiki/Foo_(bar)_(baz)）" to
            ExtractedLink("https://en.wikipedia.org/wiki/Foo_(bar)_(baz)", isPureUrl = false),
        "https://en.wikipedia.org/wiki/Foo_(bar)" to
            ExtractedLink("https://en.wikipedia.org/wiki/Foo_(bar)", isPureUrl = true),
        "API: https://example.com/v1?ids=[1,2]!" to
            ExtractedLink("https://example.com/v1?ids=[1,2]", isPureUrl = false)
    )
    for ((input, expected) in balancedCases) {
        val res = ClipboardLinkExtractor.extract(input)
        check(res == expected) {
            "Balanced parens mismatch for [$input]: got $res, expected $expected"
        }
    }

    // 4. Pure URL vs mixed text discrimination (including surrounding whitespace & uppercase scheme)
    for ((input, expectedUrl) in listOf(
        "https://github.com/owner/repo" to "https://github.com/owner/repo",
        "  https://github.com/owner/repo \n" to "https://github.com/owner/repo",
        "http://localhost:8080/health" to "http://localhost:8080/health",
        "http://192.168.1.10:3000/api" to "http://192.168.1.10:3000/api",
        "HTTPS://b23.tv/AbCdEf" to "https://b23.tv/AbCdEf"
    )) {
        val res = ClipboardLinkExtractor.extract(input)
        check(res == ExtractedLink(expectedUrl, isPureUrl = true)) {
            "Pure URL mismatch for [$input]: got $res"
        }
    }
    check(ClipboardLinkExtractor.extract("https://github.com/owner/repo.") ==
        ExtractedLink("https://github.com/owner/repo", isPureUrl = false))

    // 5. Multiple links -> always extract the first valid http/https link
    check(
        ClipboardLinkExtractor.extract("先看 https://b23.tv/First1 再看 https://xhslink.com/a/Second2") ==
            ExtractedLink("https://b23.tv/First1", isPureUrl = false)
    )
    check(
        ClipboardLinkExtractor.extract("https://a.example.com/1 https://b.example.com/2") ==
            ExtractedLink("https://a.example.com/1", isPureUrl = false)
    )
    check(
        ClipboardLinkExtractor.extract("无效示例 http:// 后面才是真链接 https://github.com/org/repo") ==
            ExtractedLink("https://github.com/org/repo", isPureUrl = false)
    )

    // 6. Non-http/https schemes & invalid / empty / plain text -> strictly rejected (null)
    val rejectedCases = listOf(
        null,
        "",
        "   \n\t  ",
        "普通中文文本，没有任何网址",
        "847291",
        "javascript:alert(1)",
        "javascript:window.open('https://evil.example.com')",
        "JAVASCRIPT:void('https://evil.example.com')",
        "file:///Users/test/secret.txt",
        "file:///tmp/https://example.com/a",
        "data:text/html,<a href='https://example.com'>x</a>",
        "vbscript:msgbox('https://example.com')",
        "ftp://ftp.example.com/file.zip",
        "mailto:test@example.com",
        "tel:+8613800138000",
        "mypeless-remote://keyboard-settings",
        "foohttp://example.com/embedded",
        "http://",
        "https://...",
        "https://not-a-domain",
        "https://a.b"
    )
    for (input in rejectedCases) {
        val res = ClipboardLinkExtractor.extract(input)
        check(res == null) { "Expected null for [$input], got $res" }
    }
}

private fun testKeyboardV3Spec(decoder: PinyinDecoder) {
    // 1. Language-aware 123 (NUMBERS) and #+= (SYMBOLS) pages
    check(IMEKeyboardLayoutSpec.lettersRows().map { it.joinToString("") } ==
        listOf("qwertyuiop", "asdfghjkl", "zxcvbnm"))

    check(IMEKeyboardLayoutSpec.numbersRows(chinese = true).map { it.joinToString("") } ==
        listOf("1234567890", "-/：；（）￥@“”", "，。？！、"))
    check(IMEKeyboardLayoutSpec.numbersRows(chinese = false).map { it.joinToString("") } ==
        listOf("1234567890", "-/:;()$&@\"", ".,?!'"))

    val zhSymbols = IMEKeyboardLayoutSpec.symbolsRows(chinese = true)
    check(zhSymbols.map { it.joinToString("") } ==
        listOf("[]{}#%^*+=", "_\\|~<>€£¥•", "《》【】「」……—·"))
    check("……" in zhSymbols[2] && zhSymbols[2].size == 9) { "Expected single ellipsis token '……' in $zhSymbols" }
    check(IMEKeyboardLayoutSpec.symbolsRows(chinese = false).map { it.joinToString("") } ==
        listOf("[]{}#%^*+=", "_\\|~<>€£¥•", ".,?!'"))

    // 2. Row 2 left key: symmetric Shift in English & Chinese idle; `'` ONLY when Chinese composing
    check(!IMEKeyboardLayoutSpec.shouldShowApostropheLeftKey(chinese = false, composing = false))
    check(!IMEKeyboardLayoutSpec.shouldShowApostropheLeftKey(chinese = false, composing = true))
    check(!IMEKeyboardLayoutSpec.shouldShowApostropheLeftKey(chinese = true, composing = false))
    check(IMEKeyboardLayoutSpec.shouldShowApostropheLeftKey(chinese = true, composing = true))

    // 3. Compound punctuation `[，/。]` / `[,/.]` tap vs swipe-up (`dy <= -16dp`)
    check(IMEKeyboardLayoutSpec.COMPOUND_SWIPE_UP_THRESHOLD_DP == 16f)
    check(IMEKeyboardLayoutSpec.compoundPunctuation(chinese = true) == CompoundPunctuation("，", "。"))
    check(IMEKeyboardLayoutSpec.compoundPunctuation(chinese = false) == CompoundPunctuation(",", "."))
    for (density in listOf(1.0f, 2.0f, 2.625f, 3.0f, 3.5f)) {
        val thresholdPx = 16f * density
        // Tap / slight drag below threshold -> primary (comma)
        check(!IMEKeyboardLayoutSpec.isCompoundSwipeUp(0f, density))
        check(!IMEKeyboardLayoutSpec.isCompoundSwipeUp(10f * density, density))
        check(!IMEKeyboardLayoutSpec.isCompoundSwipeUp(-(thresholdPx - 0.5f), density))
        check(IMEKeyboardLayoutSpec.resolveCompoundPunctuation(chinese = true, dyPx = 0f, density = density) == "，")
        check(IMEKeyboardLayoutSpec.resolveCompoundPunctuation(chinese = false, dyPx = -(thresholdPx - 0.5f), density = density) == ",")
        // Swipe up at or beyond -16dp -> secondary (period)
        check(IMEKeyboardLayoutSpec.isCompoundSwipeUp(-thresholdPx, density))
        check(IMEKeyboardLayoutSpec.isCompoundSwipeUp(-40f * density, density))
        check(IMEKeyboardLayoutSpec.resolveCompoundPunctuation(chinese = true, dyPx = -thresholdPx, density = density) == "。")
        check(IMEKeyboardLayoutSpec.resolveCompoundPunctuation(chinese = false, dyPx = -24f * density, density = density) == ".")
    }
    // Composing + compound punctuation settles #1 candidate first then appends chosen punctuation
    val writes = mutableListOf<String>()
    val s = PinyinSession({ writes.add(it); true }, {}, {}, {})
    "nihao".forEach { s.type(it.toString()) }
    s.accept(s.generation, decoder.decode(s.raw, s.generation))
    check(IMEKeyboardLayoutSpec.shouldShowApostropheLeftKey(s.chinese, s.composing))
    s.type(IMEKeyboardLayoutSpec.resolveCompoundPunctuation(chinese = true, dyPx = 0f, density = 3f))
    check(writes.takeLast(2) == listOf("泥好", "，"))
    check(!IMEKeyboardLayoutSpec.shouldShowApostropheLeftKey(s.chinese, s.composing))
    "beijing".forEach { s.type(it.toString()) }
    s.accept(s.generation, decoder.decode(s.raw, s.generation))
    s.type(IMEKeyboardLayoutSpec.resolveCompoundPunctuation(chinese = true, dyPx = -60f, density = 3f))
    check(writes.takeLast(2) == listOf("北京", "。"))

    // 4. English typing ergonomics: eligibility, auto-capitalization, double-space period
    val normalProfile = InputFieldProfile.classify(InputFieldProfile.TYPE_CLASS_TEXT)
    val emailProfile = InputFieldProfile.classify(InputFieldProfile.TYPE_CLASS_TEXT or InputFieldProfile.TYPE_TEXT_VARIATION_EMAIL_ADDRESS)
    val uriProfile = InputFieldProfile.classify(InputFieldProfile.TYPE_CLASS_TEXT or InputFieldProfile.TYPE_TEXT_VARIATION_URI)
    val passProfile = InputFieldProfile.classify(InputFieldProfile.TYPE_CLASS_TEXT or InputFieldProfile.TYPE_TEXT_VARIATION_PASSWORD)
    val numProfile = InputFieldProfile.classify(InputFieldProfile.TYPE_CLASS_NUMBER)

    check(IMEKeyboardLayoutSpec.allowsEnglishAssist(chinese = false, profile = normalProfile, composing = false))
    check(!IMEKeyboardLayoutSpec.allowsEnglishAssist(chinese = true, profile = normalProfile, composing = false))
    check(!IMEKeyboardLayoutSpec.allowsEnglishAssist(chinese = false, profile = normalProfile, composing = true))
    check(!IMEKeyboardLayoutSpec.allowsEnglishAssist(chinese = false, profile = emailProfile, composing = false))
    check(!IMEKeyboardLayoutSpec.allowsEnglishAssist(chinese = false, profile = uriProfile, composing = false))
    check(!IMEKeyboardLayoutSpec.allowsEnglishAssist(chinese = false, profile = passProfile, composing = false))
    check(!IMEKeyboardLayoutSpec.allowsEnglishAssist(chinese = false, profile = numProfile, composing = false))

    for (capInput in listOf(null, "", "   ", "\n", "line 1\n", "line 1\n  ", "Hello. ", "Hi! ", "Really? ", "Wait.  ")) {
        check(IMEKeyboardLayoutSpec.shouldAutoCapitalize(capInput)) { "Expected auto-cap for [$capInput]" }
    }
    for (noCapInput in listOf("Hello", "Hello ", "Hello.", "Hi!", "Really?", "a, ", "a: ", "example.com", "foo_bar ")) {
        check(!IMEKeyboardLayoutSpec.shouldAutoCapitalize(noCapInput)) { "Unexpected auto-cap for [$noCapInput]" }
    }

    check(IMEKeyboardLayoutSpec.DOUBLE_SPACE_PERIOD_MS == 400L)
    check(IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(120L, "hello "))
    check(IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(400L, "word "))
    check(IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(0L, "9 "))
    check(!IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(401L, "hello "))
    check(!IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(-1L, "hello "))
    check(!IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(100L, "hello"))
    check(!IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(100L, "hello. "))
    check(!IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(100L, "hello, "))
    check(!IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(100L, "  "))
    check(!IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(100L, " "))
    check(!IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(100L, ""))
    check(!IMEKeyboardLayoutSpec.shouldConvertDoubleSpaceToPeriod(100L, null))

    // 5. One-handed mode state transitions, horizontal span geometry, and locked-height invariance
    check(OneHandedMode.NORMAL.next() == OneHandedMode.LEFT)
    check(OneHandedMode.LEFT.next() == OneHandedMode.RIGHT)
    check(OneHandedMode.RIGHT.next() == OneHandedMode.NORMAL)
    check(OneHandedMode.LEFT.flipped() == OneHandedMode.RIGHT)
    check(OneHandedMode.RIGHT.flipped() == OneHandedMode.LEFT)
    check(OneHandedMode.NORMAL.flipped() == OneHandedMode.NORMAL)
    check(OneHandedMode.fromPref("left") == OneHandedMode.LEFT)
    check(OneHandedMode.fromPref("right") == OneHandedMode.RIGHT)
    check(OneHandedMode.fromPref("normal") == OneHandedMode.NORMAL)
    check(OneHandedMode.fromPref(null) == OneHandedMode.NORMAL)

    for (density in listOf(2.0f, 2.625f, 3.0f)) {
        val screenW = IMELayoutSpec.dpToPx(412, density).toFloat()
        val normalSpan = IMELayoutSpec.computeOneHandedSpan(screenW, OneHandedMode.NORMAL, density)
        check(!normalSpan.active && normalSpan.contentLeftPx == 0f && normalSpan.contentRightPx == screenW && normalSpan.railWidthPx == 0f)

        val leftSpan = IMELayoutSpec.computeOneHandedSpan(screenW, OneHandedMode.LEFT, density)
        check(leftSpan.active && leftSpan.contentLeftPx == 0f && leftSpan.contentRightPx == leftSpan.railLeftPx && leftSpan.railRightPx == screenW)
        check(leftSpan.contentWidthPx > leftSpan.railWidthPx && leftSpan.railWidthPx >= IMELayoutSpec.dpToPx(56, density))

        val rightSpan = IMELayoutSpec.computeOneHandedSpan(screenW, OneHandedMode.RIGHT, density)
        check(rightSpan.active && rightSpan.railLeftPx == 0f && rightSpan.railRightPx == rightSpan.contentLeftPx && rightSpan.contentRightPx == screenW)
        check(rightSpan.contentWidthPx == leftSpan.contentWidthPx && rightSpan.railWidthPx == leftSpan.railWidthPx)

        // Height lock regression invariant: one-handed never alters locked keyboard heights across all 4 presets
        check(IMELayoutSpec.totalDp(landscape = false, secure = false) == 296)
        check(IMELayoutSpec.totalDp(landscape = true, secure = false) == 220)
        check(IMELayoutSpec.totalDp(landscape = false, secure = true, hasInlineAutofill = false) == 248)
        check(IMELayoutSpec.totalDp(landscape = false, secure = true, hasInlineAutofill = true) == 296)
        for (preset in KeyboardHeightPreset.values()) {
            check(IMELayoutSpec.totalDp(landscape = false, secure = false, preset = preset) == preset.portraitTotalDp)
            check(IMELayoutSpec.totalDp(landscape = true, secure = false, preset = preset) == preset.landscapeTotalDp)
            check(IMELayoutSpec.totalDp(landscape = false, secure = true, hasInlineAutofill = false, preset = preset) == preset.portraitBodyDp)
            check(IMELayoutSpec.totalDp(landscape = false, secure = true, hasInlineAutofill = true, preset = preset) == preset.portraitTotalDp)
        }
    }

    // 6. TopStrip Squircle geometry & deduplicated 2x3 drawer tool deck invariants
    check(IMELayoutSpec.squircleSizeDp(landscape = false) == 34)
    check(IMELayoutSpec.squircleRadiusDp(landscape = false) == 10)
    check(IMELayoutSpec.squircleSizeDp(landscape = true) == 30)
    check(IMELayoutSpec.squircleRadiusDp(landscape = true) == 9)
    check(IMELayoutSpec.TOP_STRIP_CAPSULE_RADIUS_DP == 11)

    check(IMEDrawerSpec.ROWS == 2 && IMEDrawerSpec.COLS == 3 && IMEDrawerSpec.TOTAL_CARDS == 6)
    check(IMEDrawerSpec.ROW_1 == listOf(DrawerToolId.CLIPBOARD, DrawerToolId.AI_POLISH, DrawerToolId.SWITCH_IME))
    check(IMEDrawerSpec.ROW_2 == listOf(DrawerToolId.ONE_HANDED, DrawerToolId.NUMPAD, DrawerToolId.HIDE_KEYBOARD))
    check(IMEDrawerSpec.ALL_CARDS.size == 6 && IMEDrawerSpec.ALL_CARDS.toSet().size == 6)
    check(DrawerToolId.values().toList() == IMEDrawerSpec.ALL_CARDS)

    // Dynamic drawer card subtitles
    check(IMEDrawerSpec.clipboardSubtitle(hasShareLink = true, hasContent = true) == "含分享链接")
    check(IMEDrawerSpec.clipboardSubtitle(hasShareLink = true, hasContent = false) == "含分享链接")
    check(IMEDrawerSpec.clipboardSubtitle(hasShareLink = false, hasContent = true) == "点击查看")
    check(IMEDrawerSpec.clipboardSubtitle(hasShareLink = false, hasContent = false) == "剪贴板为空")
    check(IMEDrawerSpec.oneHandedSubtitle(OneHandedMode.NORMAL) == "全宽")
    check(IMEDrawerSpec.oneHandedSubtitle(OneHandedMode.LEFT) == "左手")
    check(IMEDrawerSpec.oneHandedSubtitle(OneHandedMode.RIGHT) == "右手")
    check(IMEDrawerSpec.numpadSubtitle(isNumpadActive = false) == "3×4 大键")
    check(IMEDrawerSpec.numpadSubtitle(isNumpadActive = true) == "返回字母")
}

private fun testVoiceInlineEngine() {
    // 1. NDJSON phased protocol parsing (new Mac) + legacy Mac backward compatibility
    check(VoiceNdjsonParser.parseLine("") == VoiceStreamEvent.Ignored)
    check(VoiceNdjsonParser.parseLine("   ") == VoiceStreamEvent.Ignored)

    val evTrans = VoiceNdjsonParser.parseLine("""{"phase":"transcribing","rawText":"今天天气真不错"}""")
    check(evTrans == VoiceStreamEvent.PhaseTranscribing("今天天气真不错")) { "Got $evTrans" }

    val evPolish = VoiceNdjsonParser.parseLine("""{"phase":"polishing","aiModel":"GPT-6 Luna · Codex"}""")
    check(evPolish == VoiceStreamEvent.PhasePolishing("GPT-6 Luna · Codex")) { "Got $evPolish" }

    val evDelta = VoiceNdjsonParser.parseLine("""{"delta":"今天天气真不错，\n适合出门。"}""")
    check(evDelta == VoiceStreamEvent.Delta("今天天气真不错，\n适合出门。")) { "Got $evDelta" }

    val evDone = VoiceNdjsonParser.parseLine(
        """{"ok":true,"text":"今天天气真不错，适合出门。","rawText":"今天天气真不错适合出门","aiModel":"GPT-6 Luna · Codex","polished":true,"meta":{"ms":412}}"""
    )
    check(
        evDone == VoiceStreamEvent.Completed(
            ok = true,
            text = "今天天气真不错，适合出门。",
            rawText = "今天天气真不错适合出门",
            aiModel = "GPT-6 Luna · Codex",
            polished = true
        )
    ) { "Got $evDone" }

    // Legacy Mac compatibility: only delta + ok/finalText or ok/text (no phase/rawText/aiModel/polished)
    val legacyFinalText = VoiceNdjsonParser.parseLine("""{"ok":true,"finalText":"旧版电脑结果"}""")
    check(
        legacyFinalText == VoiceStreamEvent.Completed(
            ok = true,
            text = "旧版电脑结果",
            rawText = "",
            aiModel = "",
            polished = false
        )
    ) { "Got $legacyFinalText" }
    val legacyText = VoiceNdjsonParser.parseLine("""{"ok":true,"text":"旧版共享麦结果"}""")
    check(
        legacyText == VoiceStreamEvent.Completed(
            ok = true,
            text = "旧版共享麦结果",
            rawText = "",
            aiModel = "",
            polished = false
        )
    ) { "Got $legacyText" }
    val errFrame = VoiceNdjsonParser.parseLine("""{"ok":false,"error":"provider timeout"}""")
    check(errFrame is VoiceStreamEvent.Completed && !errFrame.ok && errFrame.error == "provider timeout")
    // Unicode escape + unknown future phase safely ignored
    val unicodeDelta = VoiceNdjsonParser.parseLine("""{"delta":"\u4f60\u597d\"\\"}""")
    check(unicodeDelta == VoiceStreamEvent.Delta("你好\"\\")) { "Got $unicodeDelta" }
    check(VoiceNdjsonParser.parseLine("""{"phase":"future_stage","x":1}""") == VoiceStreamEvent.Ignored)

    // 2. VoicePopQueue: 1..3 code-point stepping, 35..55ms delay cadence, emoji surrogate safety
    val q = VoicePopQueue()
    q.startConnecting()
    check(q.phase == VoicePhase.CONNECTING && !q.canSkipPolish)
    q.startListening()
    check(q.phase == VoicePhase.LISTENING && !q.canSkipPolish)

    q.onLivePreview("今天天气😀真好我们一起去公园散步吧看看风景")
    val steps = mutableListOf<String>()
    while (q.hasPending) {
        val delay = q.nextStepDelayMs()
        check(delay in VoicePopQueue.MIN_STEP_DELAY_MS..VoicePopQueue.MAX_STEP_DELAY_MS) { "Out of cadence: $delay" }
        val prevCp = q.displayedText.codePointCount(0, q.displayedText.length)
        check(q.step())
        val curCp = q.displayedText.codePointCount(0, q.displayedText.length)
        val adv = curCp - prevCp
        check(adv in 1..3) { "Expected 1..3 code points per step, got $adv" }
        // Never produce unpaired UTF-16 surrogates
        for (idx in q.displayedText.indices) {
            val ch = q.displayedText[idx]
            if (Character.isHighSurrogate(ch)) {
                check(idx + 1 < q.displayedText.length && Character.isLowSurrogate(q.displayedText[idx + 1]))
            }
        }
        steps.add(q.displayedText)
    }
    check(steps.size >= 5 && q.displayedText == "今天天气😀真好我们一起去公园散步吧看看风景")

    // 3. Anti-rollback / anti-collapse during STT preview retraction and homophone revision
    q.reset()
    q.startListening()
    q.onLivePreview("今天天汽真不错")
    repeat(3) { q.step() } // 2 + 2 + 1 = 5 code points ("今天天汽真")
    val beforeRetract = q.displayedText
    val beforeRetractCp = beforeRetract.codePointCount(0, beforeRetract.length)
    check(beforeRetractCp >= 3)
    // Transient shorter prefix retraction from STT must NOT shrink displayedText
    check(!q.onLivePreview(beforeRetract.take(2)))
    check(q.displayedText == beforeRetract)
    // Homophone revision ("今天天汽真不错" -> "今天天气真不错呀") updates in-place without collapsing back to common prefix
    val revised = q.onLivePreview("今天天气真不错呀")
    check(revised)
    check(q.displayedText.codePointCount(0, q.displayedText.length) == beforeRetractCp)
    check(q.displayedText.startsWith("今天天气"))
    while (q.hasPending) q.step()
    check(q.displayedText == "今天天气真不错呀")

    // 4. Phased transcribing -> polishing -> delta smooth transition (zero prefix collapse) -> completed
    q.reset()
    q.startListening()
    q.onLivePreview("今天天气")
    q.step()
    // phase=transcribing immediately completes full rawText
    check(q.onStreamEvent(VoiceStreamEvent.PhaseTranscribing("今天天气真好我们去公园")))
    check(q.phase == VoicePhase.TRANSCRIBING)
    check(q.rawText == "今天天气真好我们去公园")
    check(q.displayedText == "今天天气真好我们去公园")
    check(!q.hasPending && !q.canSkipPolish)

    // phase=polishing activates aiModel + canSkipPolish while keeping full rawText visible
    check(!q.onStreamEvent(VoiceStreamEvent.PhasePolishing("GPT-6 Luna · Codex")))
    check(q.phase == VoicePhase.POLISHING)
    check(q.aiModel == "GPT-6 Luna · Codex")
    check(q.canSkipPolish)
    check(q.displayedText == "今天天气真好我们去公园")

    // Early delta that is a prefix of rawText holds full rawText without collapsing to 2 chars
    check(!q.onStreamEvent(VoiceStreamEvent.Delta("今天")))
    check(q.displayedText == "今天天气真好我们去公园")
    check(!q.onStreamEvent(VoiceStreamEvent.Delta("天气真好")))
    check(q.displayedText == "今天天气真好我们去公园")

    // Once polished text diverges (punctuation inserted), transitions smoothly without going empty
    val diverged = q.onStreamEvent(VoiceStreamEvent.Delta("，我们去公园玩吧。"))
    check(diverged || q.hasPending)
    check(q.displayedText.isNotEmpty() && q.displayedText.startsWith("今天天气真好，"))
    while (q.hasPending) q.step()
    check(q.displayedText == "今天天气真好，我们去公园玩吧。")

    // Terminal event pins authoritative finalText, polished=true, canSkipPolish=false
    q.onStreamEvent(
        VoiceStreamEvent.Completed(
            ok = true,
            text = "今天天气真好，我们去公园玩吧。",
            rawText = "今天天气真好我们去公园",
            aiModel = "GPT-6 Luna · Codex",
            polished = true
        )
    )
    check(q.phase == VoicePhase.COMPLETED && q.polished && !q.canSkipPolish)
    check(q.displayedText == "今天天气真好，我们去公园玩吧。")

    // 5. Skip Polish state machine (0ms rawText commit + unavailable when rawText empty or not polishing)
    val skipQ = VoicePopQueue()
    skipQ.startListening()
    check(skipQ.skipPolish() == null)
    skipQ.onStreamEvent(VoiceStreamEvent.PhaseTranscribing("原始口述文本"))
    check(!skipQ.canSkipPolish && skipQ.skipPolish() == null)
    skipQ.onStreamEvent(VoiceStreamEvent.PhasePolishing("Claude 4.5 Sonnet · Anthropic"))
    check(skipQ.canSkipPolish)
    val skippedRaw = skipQ.skipPolish()
    check(skippedRaw == "原始口述文本")
    check(skipQ.phase == VoicePhase.COMPLETED && !skipQ.polished && !skipQ.canSkipPolish)
    check(skipQ.displayedText == "原始口述文本")
    // Legacy Mac polishing without rawText cannot skip
    val legacyQ = VoicePopQueue()
    legacyQ.onStreamEvent(VoiceStreamEvent.PhasePolishing(""))
    check(!legacyQ.canSkipPolish && legacyQ.skipPolish() == null)

    // 6. Width-aware Model Badge + Elapsed Timer formatting
    check(VoiceModelBadge.formatPolishingBadge("GPT-6 Luna · Codex", maxCols = 24) == "✦ GPT-6 Luna · Codex")
    check(VoiceModelBadge.formatPolishingBadge("GPT-6 Luna · Codex", maxCols = 16) == "✦ GPT-6 Luna")
    check(VoiceModelBadge.formatPolishingBadge("Claude 4.5 Sonnet · Anthropic", maxCols = 20) == "✦ Claude 4.5 Sonnet")
    check(VoiceModelBadge.formatPolishingBadge("", maxCols = 16) == "✦ AI 润色")
    check(VoiceModelBadge.formatElapsed(0L) == "0:00")
    check(VoiceModelBadge.formatElapsed(4_900L) == "0:04")
    check(VoiceModelBadge.formatElapsed(65_000L) == "1:05")

    // 7. Post-polish 6-second Revert-to-Raw (`✦ 已润色 · 用原稿`) policy + round-trip
    check(VoiceRevertPolicy.TTL_MS == 6_000L)
    check(VoiceRevertPolicy.create("同文", "同文", "GPT-6", polished = true, nowMs = 1000L, connectionToken = 7) == null)
    check(VoiceRevertPolicy.create("润色文", "原稿", "GPT-6", polished = false, nowMs = 1000L, connectionToken = 7) == null)
    check(VoiceRevertPolicy.create("润色文", "", "GPT-6", polished = true, nowMs = 1000L, connectionToken = 7) == null)
    val offer = VoiceRevertPolicy.create("今天天气真好。", "今天天气真好", "GPT-6 Luna", polished = true, nowMs = 1000L, connectionToken = 7)
    check(offer != null && offer.pillLabel == "✦ 已润色 · 用原稿" && offer.expiresAtMs == 7000L)
    check(VoiceRevertPolicy.canRevert(offer, nowMs = 6999L, currentConnectionToken = 7, selectedText = "", textBeforeCursor = "前缀今天天气真好。"))
    check(!VoiceRevertPolicy.canRevert(offer, nowMs = 7000L, currentConnectionToken = 7, selectedText = "", textBeforeCursor = "前缀今天天气真好。"))
    check(!VoiceRevertPolicy.canRevert(offer, nowMs = 2000L, currentConnectionToken = 8, selectedText = "", textBeforeCursor = "前缀今天天气真好。"))
    check(!VoiceRevertPolicy.canRevert(offer, nowMs = 2000L, currentConnectionToken = 7, selectedText = "选区", textBeforeCursor = "前缀今天天气真好。"))
    check(!VoiceRevertPolicy.canRevert(offer, nowMs = 2000L, currentConnectionToken = 7, selectedText = "", textBeforeCursor = "已被用户修改"))

    // 8. Scheme B inline policy: non-password + no selection + 350ms guard + zero double-write / zero residue / field-switch isolation
    check(VoiceInlinePolicy.canStartInline(secure = false, polishMode = false, selectedText = ""))
    check(VoiceInlinePolicy.canStartInline(secure = false, polishMode = false, selectedText = null))
    check(!VoiceInlinePolicy.canStartInline(secure = true, polishMode = false, selectedText = ""))
    check(!VoiceInlinePolicy.canStartInline(secure = false, polishMode = true, selectedText = ""))
    check(!VoiceInlinePolicy.canStartInline(secure = false, polishMode = false, selectedText = "selected"))
    check(VoiceInlinePolicy.isSelfComposingSelection(true, 10, 10, 5, 10, 5, nowMs = 1000L, selfGuardUntilMs = 1350L))
    check(VoiceInlinePolicy.isSelfComposingSelection(true, 10, 10, 5, 10, 5, nowMs = 2000L, selfGuardUntilMs = 1350L))
    check(!VoiceInlinePolicy.isSelfComposingSelection(true, 3, 8, -1, -1, 5, nowMs = 1000L, selfGuardUntilMs = 1350L))
    check(!VoiceInlinePolicy.isSelfComposingSelection(true, 2, 2, -1, -1, 5, nowMs = 2000L, selfGuardUntilMs = 1350L))

    // Simulated InputConnection end-to-end verification: atomic commit, cancel zero-residue, field-switch recovery, revert-to-raw
    run {
        var doc1Committed = "前文"
        var doc1Composing = ""
        var doc1FinishCount = 0
        var doc2Committed = "新框原文"
        var doc2Composing = ""
        var activeDoc = 1

        fun simSetComposing(targetDoc: Int, text: String) {
            check(targetDoc == activeDoc)
            if (targetDoc == 1) doc1Composing = text else doc2Composing = text
        }
        fun simCommit(targetDoc: Int, text: String) {
            check(targetDoc == activeDoc)
            if (targetDoc == 1) {
                doc1Composing = ""
                doc1Committed += text
            } else {
                doc2Composing = ""
                doc2Committed += text
            }
        }
        fun simCancel(targetDoc: Int) {
            if (targetDoc == 1 && activeDoc == 1) {
                doc1Composing = ""
                doc1FinishCount++
            }
        }

        // (a) Inline stream -> atomic commit (zero double-write) -> revert-to-raw
        val flow = VoicePopQueue()
        flow.startListening()
        flow.onLivePreview("测试一下")
        while (flow.hasPending) { flow.step(); simSetComposing(1, flow.displayedText) }
        check(doc1Composing == "测试一下" && doc1Committed == "前文")
        flow.onStreamEvent(VoiceStreamEvent.PhaseTranscribing("测试一下语音"))
        simSetComposing(1, flow.displayedText)
        check(doc1Composing == "测试一下语音")
        flow.onStreamEvent(VoiceStreamEvent.PhasePolishing("GPT-6 Luna · Codex"))
        flow.onStreamEvent(VoiceStreamEvent.Delta("测试一下语音。"))
        while (flow.hasPending) { flow.step(); simSetComposing(1, flow.displayedText) }
        simCommit(1, "测试一下语音。")
        check(doc1Composing.isEmpty() && doc1Committed == "前文测试一下语音。")
        // Revert to raw using deleteSurroundingText + commitText(rawText)
        val rev = VoiceRevertPolicy.create("测试一下语音。", "测试一下语音", "GPT-6 Luna · Codex", true, 5000L, 1)!!
        check(VoiceRevertPolicy.canRevert(rev, 6000L, 1, "", doc1Committed))
        doc1Committed = doc1Committed.dropLast(rev.finalText.length) + rev.rawText
        check(doc1Committed == "前文测试一下语音")

        // (b) Cancel clears composing with zero residue
        simSetComposing(1, "半截草稿")
        check(doc1Composing == "半截草稿")
        simCancel(1)
        check(doc1Composing.isEmpty() && doc1FinishCount == 1 && doc1Committed == "前文测试一下语音")

        // (c) Field switch mid-session detaches and never touches doc2
        simSetComposing(1, "正在说话")
        activeDoc = 2
        val detached = activeDoc != 1
        check(detached && doc2Committed == "新框原文" && doc2Composing.isEmpty())
    }
    println("VoicePopQueue, NDJSON phases, skip-polish, revert-to-raw & inline policy checks passed")
}

fun main(args: Array<String>) {
    testLanguageModelPackAndViterbi()
    testOptionalPacksAndUserDomainsAndStatus()
    testAIPredictControllerAndSlot2AntiFlicker()
    testOovFirstSyllableRecall()
    testPolishStyleContract()
    testVoiceInlineEngine()
    testBasePackSync()
    testLayoutSpec()
    testInputFieldProfile()
    testClipboardLinkExtractor()
    val dir = File(args.firstOrNull() ?: "testdata/ime")
    val baseFile = File(dir, "base-sample.pack")
    val base = PinyinPack.open(baseFile, false)
    val personal = File(dir, "personal-sample.pack").readBytes()
    val empty = File(dir, "personal-empty.pack").readBytes()
    val personalPack = PinyinPack(ByteBuffer.wrap(personal), true)
    val decoder = PinyinDecoder(base, personalPack)
    testKeyboardV3Spec(decoder)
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
    testPreeditCursorEditing(decoder)
    testV2Engine(base, personalPack)
    val temp = Files.createTempDirectory("ime-test").toFile()
    try {
        storage(temp, personal, empty)
    } finally {
        temp.deleteRecursively()
    }
    // Also validate Go-generated golden v2 packs (assoc-sample, base-en-sample, domain-tech-sample)
    val goldenAssoc = AssocPack.open(File(dir, "assoc-sample.pack"))
    check(goldenAssoc.next("北京") == listOf("天气" to 65000, "大学" to 200))
    check(goldenAssoc.next("微信") == listOf("群" to 456))
    val goldenEn = PinyinPack.open(File(dir, "base-en-sample.pack"), false, PinyinPack.ENGLISH_LIMIT)
    val goldenDomainBytes = File(dir, "domain-tech-sample.pack").readBytes()
    val goldenDomain = PinyinPack(ByteBuffer.wrap(goldenDomainBytes), false, PinyinPack.DOMAIN_LIMIT)
    check(IMEPackStore.sha256Hex(goldenDomainBytes) == "3645b13b7e99f931e536f73681392cda26f6b61837dc308a43b2f889cc466c69")
    val goldenMulti = PinyinDecoder(base, personalPack, domains = listOf(goldenDomain), english = goldenEn, assoc = goldenAssoc)
    check(goldenMulti.next("北京", 42).first().text == "天气")
    check(goldenMulti.decode("guangkejiao", 42).first().text == "光刻胶")
    check(goldenMulti.decode("nihaogithub", 42).first().text == "泥好GitHub")
    check(goldenMulti.decodeEnglish("gith", 42).first().text == "GitHub")
    check(goldenMulti.decodeEnglish("githbu", 42).first().text == "GitHub")

    // Verify inline composing text lifecycle (setComposingText / atomic commitText / empty backspace / field switch)
    run {
        var committed = StringBuilder()
        var composingSpan = ""
        var finishCalls = 0
        var activeDocId = 1
        var crossDocWrites = 0
        var composingActive = false
        var lastComposingText = ""
        var composingDocId = -1

        fun setComposingText(text: String, expectedDoc: Int) {
            if (expectedDoc != activeDocId) crossDocWrites++
            composingSpan = text
            composingActive = text.isNotEmpty()
            lastComposingText = text
            composingDocId = if (composingActive) expectedDoc else -1
        }

        fun commitText(text: String, expectedDoc: Int): Boolean {
            if (expectedDoc != activeDocId) crossDocWrites++
            // InputConnection.commitText atomically replaces composing span
            composingSpan = ""
            composingActive = false
            lastComposingText = ""
            composingDocId = -1
            committed.append(text)
            return true
        }

        fun clearComposing(erase: Boolean) {
            if (!composingActive) {
                lastComposingText = ""
                composingDocId = -1
                return
            }
            val targetDoc = composingDocId
            composingActive = false
            lastComposingText = ""
            composingDocId = -1
            if (erase && targetDoc == activeDocId) {
                composingSpan = ""
                finishCalls++
            }
        }

        val s = PinyinSession(
            commit = { text -> commitText(text, activeDocId) },
            delete = { if (committed.isNotEmpty()) committed.deleteCharAt(committed.length - 1) },
            enter = { committed.append('\n') },
            overflow = {}
        )

        fun syncComposing() {
            if (s.composing && !s.secure && !s.voice) {
                val preedit = s.preview
                if (!composingActive || lastComposingText != preedit || composingDocId != activeDocId) {
                    setComposingText(preedit, activeDocId)
                }
            } else if (composingActive) {
                clearComposing(erase = true)
            }
        }

        for (c in "nihao") {
            s.type(c.toString())
            syncComposing()
        }
        s.accept(s.generation, plain.decode(s.raw, s.generation, s.previous))
        check(composingActive && composingSpan == "ni hao" && committed.isEmpty())

        // Partial candidate pick updates inline composing span to "你 hao"
        val partial = s.allChoices.first { it.text == "你" && it.consumed == 2 }
        check(s.choose(partial))
        syncComposing()
        check(composingActive && composingSpan == "你 hao" && committed.isEmpty())

        // Backspace undoes partial pick and then empties composing span cleanly
        s.backspace(); syncComposing()
        check(composingActive && composingSpan == "ni hao")
        repeat(5) { s.backspace(); syncComposing() }
        check(!composingActive && composingSpan.isEmpty() && finishCalls == 1 && committed.isEmpty())

        // Commit replaces composing span atomically (zero double-write)
        for (c in "nihao") { s.type(c.toString()); syncComposing() }
        s.accept(s.generation, plain.decode(s.raw, s.generation, s.previous))
        s.type(" ")
        syncComposing()
        check(!composingActive && composingSpan.isEmpty() && committed.toString() == "你好")

        // Syllable-spaced composing + Enter raw commit (zero double-write, zero leftover spaces)
        for (c in "fansile") { s.type(c.toString()); syncComposing() }
        check(composingActive && composingSpan == "fan si le")
        s.returnKey()
        syncComposing()
        check(!composingActive && composingSpan.isEmpty() && committed.toString() == "你好fansile")

        for (c in "iphone") { s.type(c.toString()); syncComposing() }
        check(composingActive && composingSpan == "iphone")
        s.returnKey()
        syncComposing()
        check(!composingActive && composingSpan.isEmpty() && committed.toString() == "你好fansileiphone")

        // Switching input field resets local tracking without polluting the new field
        for (c in "beij") { s.type(c.toString()); syncComposing() }
        check(composingActive && composingSpan == "bei j")
        activeDocId = 2
        clearComposing(erase = false)
        s.reset()
        check(!composingActive && lastComposingText.isEmpty() && crossDocWrites == 0)
    }

    // Syllable spacing formatter & partial-pick preedit tests
    run {
        check(PinyinDecoder.formatPreedit("fansile") == "fan si le")
        check(PinyinDecoder.formatPreedit("jintiantianqizhenhao") == "jin tian tian qi zhen hao")
        check(PinyinDecoder.formatPreedit("nihao") == "ni hao")
        check(PinyinDecoder.formatPreedit("zhongguo") == "zhong guo")
        check(PinyinDecoder.formatPreedit("jint") == "jin t")
        check(PinyinDecoder.formatPreedit("zh") == "zh")
        check(PinyinDecoder.formatPreedit("zhon") == "zhon")
        check(PinyinDecoder.formatPreedit("jintia") == "jin tia")
        check(PinyinDecoder.formatPreedit("fansi") == "fan si")
        check(PinyinDecoder.formatPreedit("wanshang") == "wan shang")
        check(PinyinDecoder.formatPreedit("xi'an") == "xi'an")
        check(PinyinDecoder.formatPreedit("xian") == "xian")
        check(PinyinDecoder.formatPreedit("woquxi'an") == "wo qu xi'an")
        check(PinyinDecoder.formatPreedit("") == "")
        check(PinyinDecoder.formatPreedit("a") == "a")
        for (en in listOf("iphone", "github", "gpt", "hello", "android", "chatgpt", "kotlin", "ok", "at", "os", "nh", "bjdx")) {
            check(PinyinDecoder.formatPreedit(en) == en)
        }

        // Partial pick: selected="今天" + raw="wanshang" -> preview == "今天 wan shang"
        val partialPack = PinyinPack(
            ByteBuffer.wrap(
                buildMpy1(
                    personal = false,
                    revision = 1L,
                    inputWords = listOf(
                        BuildWord("今天", 90000, listOf("jintian" to "jt")),
                        BuildWord("晚上", 85000, listOf("wanshang" to "ws"))
                    )
                )
            ),
            false
        )
        val partialDec = PinyinDecoder(partialPack, null)
        val out = mutableListOf<String>()
        val ps = PinyinSession({ out.add(it); true }, {}, {}, {})
        for (c in "jintianwanshang") ps.type(c.toString())
        check(ps.preview == "jin tian wan shang")
        ps.accept(ps.generation, partialDec.decode(ps.raw, ps.generation, ps.previous))
        val jt = ps.allChoices.first { it.text == "今天" && it.consumed == 7 }
        check(ps.choose(jt))
        check(ps.composing && ps.selectedText == "今天" && ps.raw == "wanshang" && ps.preview == "今天 wan shang")
        ps.accept(ps.generation, partialDec.decode(ps.raw, ps.generation, ps.previous))
        check(ps.chooseAt(0) && out.single() == "今天晚上" && !ps.composing)
        println("Pinyin preedit syllable spacing tests passed")
    }

    if (args.size > 1) {
        val target = File(args[1])
        if (target.isDirectory) {
            val prodBase = PinyinPack.open(File(target, "base-zh.pack"), false, PinyinPack.BASE_LIMIT)
            val prodEn = PinyinPack.open(File(target, "base-en.pack"), false, PinyinPack.ENGLISH_LIMIT)
            val prodAssoc = AssocPack.open(File(target, "assoc-zh.pack"))
            val prodAiBytes = File(target, "pack-tech-ai-dev.pack").readBytes()
            val prodSemiBytes = File(target, "pack-tech-semi-ee.pack").readBytes()
            val prodAi = PinyinPack(ByteBuffer.wrap(prodAiBytes), false, PinyinPack.DOMAIN_LIMIT)
            val prodSemi = PinyinPack(ByteBuffer.wrap(prodSemiBytes), false, PinyinPack.DOMAIN_LIMIT)
            check(prodAssoc.edgesCount == 360000)

            // Verify MPA1 real assoc-zh.pack collocations
            for ((src, expected) in mapOf(
                "今天" to listOf("天气", "晚上", "下午"),
                "微信" to listOf("群", "支付", "好友"),
                "手机" to listOf("号", "屏幕", "电量")
            )) {
                val links = prodAssoc.next(src, limit = 5).map { it.first }
                println("assoc $src -> $links")
                for (want in expected) {
                    check(want in links) { "assoc $src missing $want: $links" }
                }
            }

            // Verify real v2 bilingual + tech domain packs decoding
            val production = PinyinDecoder(prodBase, null, domains = listOf(prodAi, prodSemi), english = prodEn, assoc = prodAssoc)
            for ((query, expected) in listOf(
                "nihao" to "你好",
                "bjdx" to "北京大学",
                "bei'jing" to "北京",
                "weixin" to "微信",
                "guangkejiao" to "光刻胶",
                "liupian" to "流片",
                "aimoxing" to "AI模型",
                "cowos" to "CoWoS",
                "hbm" to "HBM",
                "github" to "GitHub",
                "dizhishipei" to "低秩适配",
                "quoudianrong" to "去耦电容",
                "jintiantianqizhenhao" to "今天天气真好",
                "womendouhenxihuan" to "我们都很喜欢",
                "yingai" to "应该",
                "zidao" to "知道",
                "sihou" to "时候",
                "nhiao" to "你好",
                "womne" to "我们",
                "shenem" to "什么",
                "buhaoyis" to "不好意思",
                "niihao" to "你好",
                "kyei" to "可以",
                "woken" to "我们",
                "xihuna" to "喜欢",
                "yingagi" to "应该",
                "nihoa" to "你好",
                "shenne" to "什么",
                "wommen" to "我们",
                "zende" to "真的",
                "zenmeyan" to "怎么样",
                "jvede" to "觉得",
                // Multi-syllable / sentence-level local typo tolerance
                "jintaintianqi" to "今天天气",
                "jintaintianqizhenhao" to "今天天气真好",
                "jintiantianqizenhao" to "今天天气真好",
                "womnedouhenxihuan" to "我们都很喜欢",
                "wommendouhenxihuan" to "我们都很喜欢",
                "zhegesihou" to "这个时候",
                "kyeima" to "可以吗",
                "jintizntianqi" to "今天天气",
                "womemdouqu" to "我们都去",
                "niihaoma" to "你好吗",
                "mingtinwanshang" to "明天晚上"
            )) {
                val choices = production.decode(query, 1, limit = 16)
                val hitIdx = choices.indexOfFirst { it.text == expected && it.consumed == query.length }
                println("decode $query -> top=${choices.take(5).map { "${it.text}(${it.consumed})" }} hit=${if (hitIdx >= 0) "#${hitIdx + 1}" else "MISS"}")
                check(hitIdx in 0..4) { "decode $query missing $expected in top 5: ${choices.take(10).map { it.text }}" }
            }

            // Verify cursor-context association longest-match (4/3/2/1 chars) on real assoc-zh.pack
            check(PinyinDecoder.extractHanTail("我觉得今天北京") == "今天北京")
            check(PinyinDecoder.suffixQueries("我觉得今天北京") == listOf("今天北京", "天北京", "北京", "京"))
            val ctxToday = production.nextForContext("我觉得今天", 9L, extra = listOf("自定义词"))
            check(ctxToday.first().text == "自定义词")
            check(ctxToday.any { it.text == "天气" } && ctxToday.any { it.text == "晚上" })
            val ctxWechat = production.nextForContext("请发微信", 10L)
            check(ctxWechat.any { it.text == "群" } && ctxWechat.any { it.text == "支付" })

            // Verify polyphone & 2-letter English/Traditional anti-hijack on real v2 packs
            for ((query, first, forbid) in listOf(
                Triple("di", "地", listOf("的", "di", "提")),
                Triple("fou", "否", listOf("不", "妚", "紑")),
                Triple("liao", "聊", listOf("了")),
                Triple("hu", "户", listOf("和", "戏", "核")),
                Triple("na", "那", listOf("Na", "内", "南")),
                Triple("he", "和", listOf("He", "he")),
                Triple("gei", "给", listOf("給"))
            )) {
                val top5 = production.decode(query, 1, limit = 16).take(5)
                println("clean $query -> top5=${top5.map { "${it.text}(${it.consumed})" }}")
                check(top5.first().text == first) { "clean $query expected first $first, got ${top5.map { it.text }}" }
                for (bad in forbid) {
                    check(top5.none { it.text == bad }) { "clean $query hijacked by $bad: ${top5.map { it.text }}" }
                }
            }

            // Verify real pack-tech-*.pack install via IMEPackStore whole-file SHA-256 contract
            val prodTemp = Files.createTempDirectory("ime-prod-domains").toFile()
            try {
                val prodStore = IMEPackStore(prodTemp) { from, to ->
                    Files.move(File(from).toPath(), File(to).toPath(), StandardCopyOption.ATOMIC_MOVE)
                }
                val srcId = "f".repeat(32)
                prodStore.apply("select", srcId, 1uL)
                val recAi = IMEPackStore.DomainRecommendation(
                    "tech-ai-dev", "1", prodAiBytes.size.toLong(), IMEPackStore.sha256Hex(prodAiBytes),
                    "https://github.com/ybbapp/mypeless/releases/download/ime-domains/pack-tech-ai-dev.pack"
                )
                val recSemi = IMEPackStore.DomainRecommendation(
                    "tech-semi-ee", "1", prodSemiBytes.size.toLong(), IMEPackStore.sha256Hex(prodSemiBytes),
                    "https://github.com/ybbapp/mypeless/releases/download/ime-domains/pack-tech-semi-ee.pack"
                )
                prodStore.apply("recommend", srcId, 1uL, recommendations = listOf(recAi, recSemi))
                prodStore.installDomain(recAi, prodAiBytes)
                prodStore.installDomain(recSemi, prodSemiBytes)
                check(prodStore.installedDomainIds() == listOf("tech-ai-dev", "tech-semi-ee"))
                check(prodStore.readDomains().size == 2)
            } finally {
                prodTemp.deleteRecursively()
            }
            println("Real v2 bilingual + assoc + tech domain packs verified")
        } else {
            val production = PinyinDecoder(PinyinPack.open(target, false), null)
            for ((key, value) in mapOf("nihao" to "你好", "beijing" to "北京", "bei'jing" to "北京",
                "bjdx" to "北京大学", "beijingdaxue" to "北京大学", "jintiantianqi" to "今天天气")) {
                val first = production.decode(key, 1).first()
                println("$key ${first.text}")
                check(first.text == value && first.consumed == key.length) { "$key $first" }
            }
            println("Full dictionary checks passed")
        }
    }

    // End-to-end UserLexiconStore learning, boost, cursor/post-commit association, and sync round-trip
    run {
        val lexDir = Files.createTempDirectory("mypeless-userlex-kt").toFile()
        try {
            val baseFile = File(lexDir, "base.pack").apply {
                writeBytes(
                    buildMpy1(
                        personal = false,
                        revision = 1,
                        inputWords = listOf(
                            BuildWord("周末", 80000, listOf("zhoumo" to "zm")),
                            BuildWord("录影", 85000, listOf("luying" to "ly")),
                            BuildWord("露营", 30000, listOf("luying" to "ly")),
                            BuildWord("行陈", 90000, listOf("xingchen" to "xc")),
                            BuildWord("星辰", 10000, listOf("xingchen" to "xc")),
                            BuildWord("格", 90000, listOf("ge" to "g")),
                            BuildWord("阁", 10000, listOf("ge" to "g")),
                            BuildWord("愉快", 50000, listOf("yukuai" to "yk"))
                        )
                    )
                )
            }
            val assocFile = File(lexDir, "assoc.pack").apply {
                writeBytes(
                    buildMpa1(
                        mapOf(
                            "周末" to listOf("愉快" to 5000, "露营" to 1000, "加班" to 3000)
                        )
                    )
                )
            }
            val lexBase = PinyinPack.open(baseFile, personal = false)
            val lexAssoc = AssocPack.open(assocFile)
            val lexDecoder = PinyinDecoder(base = lexBase, personal = null, assoc = lexAssoc)

            // Phase 1: Simulate committing ("周末" -> "露营"), multi-segment ("星辰阁"), and OOV ("星野营")
            run {
                val store = UserLexiconStore(lexDir)
                val committedOut = mutableListOf<String>()
                val session = PinyinSession(
                    commit = { committedOut.add(it); true },
                    delete = {},
                    enter = {},
                    overflow = {}
                )
                session.onTransformCandidates = { raw, candidates, _, gen, secure ->
                    UserLexiconBridge.apply(store, raw, candidates, gen, secure)
                }
                session.onExtraAssociations = { prev, limit, secure ->
                    if (secure) emptyList() else store.associations(prev, limit)
                }
                session.onCommit = { committed ->
                    store.recordCommit(
                        text = committed.text,
                        pinyin = committed.keys.ifEmpty { null },
                        prevContext = committed.previous.ifEmpty { null },
                        secure = session.secure
                    )
                }

                repeat(2) {
                    for (ch in "zhoumo") session.type(ch.toString())
                    session.accept(session.generation, lexDecoder.decode(session.raw, session.generation, session.previous))
                    check(session.chooseAt(0)) // commits "周末"

                    for (ch in "luying") session.type(ch.toString())
                    session.accept(session.generation, lexDecoder.decode(session.raw, session.generation, session.previous))
                    val campIdx = session.allChoices.indexOfFirst { it.text == "露营" && it.consumed == 6 }
                    check(campIdx >= 0)
                    check(session.chooseAt(campIdx))
                    check(session.lastCommit?.text == "露营" && session.lastCommit?.keys == "luying" && session.lastCommit?.previous == "周末")
                }

                // Compose multi-segment word "星辰阁" via partial pick ("星辰" + "阁") twice
                repeat(2) {
                    session.reset()
                    for (ch in "xingchenge") session.type(ch.toString())
                    session.accept(session.generation, lexDecoder.decode(session.raw, session.generation, session.previous))
                    val xcIdx = session.allChoices.indexOfFirst { it.text == "星辰" && it.consumed == 8 }
                    check(xcIdx >= 0 && session.chooseAt(xcIdx))
                    session.accept(session.generation, lexDecoder.decode(session.raw, session.generation, session.previous))
                    val geIdx = session.allChoices.indexOfFirst { it.text == "阁" && it.consumed == 2 }
                    check(geIdx >= 0 && session.chooseAt(geIdx))
                    check(session.lastCommit?.text == "星辰阁" && session.lastCommit?.keys == "xingchenge")
                }

                // Brand-new OOV self-coined word not constructible from lexBase
                store.recordCommit(text = "星野营", pinyin = "xingyeying", prevContext = null, secure = false)
                store.recordCommit(text = "星野营", pinyin = "xingyeying", prevContext = null, secure = false)

                // Secure mode must never persist learned words or bigrams
                store.recordCommit(text = "绝密词", pinyin = "juemici", prevContext = "周末", secure = true)

                // Explicit flush persists debounced writes synchronously before simulating restart
                store.flush()
            }

            // Phase 2: Reconstruct UserLexiconStore from disk (simulating process restart)
            val restarted = UserLexiconStore(lexDir)
            val restartSession = PinyinSession(commit = { true }, delete = {}, enter = {}, overflow = {})
            restartSession.onTransformCandidates = { raw, candidates, _, gen, secure ->
                UserLexiconBridge.apply(restarted, raw, candidates, gen, secure)
            }
            restartSession.onExtraAssociations = { prev, limit, secure ->
                if (secure) emptyList() else restarted.associations(prev, limit)
            }

            // OOV self-coined word "星野营" is injected from scratch at #1 and selectable via PinyinSession.chooseAt
            for (ch in "xingyeying") restartSession.type(ch.toString())
            val rawOov = lexDecoder.decode(restartSession.raw, restartSession.generation)
            check(rawOov.none { it.text == "星野营" })
            restartSession.accept(restartSession.generation, rawOov)
            check(restartSession.allChoices.first().text == "星野营" && restartSession.allChoices.first().consumed == 10)
            check(restartSession.chooseAt(0))

            // Multi-segment composed word "星辰阁" rises above higher-freq "行陈格" at #1 while keeping partial candidates
            restartSession.reset()
            for (ch in "xingchenge") restartSession.type(ch.toString())
            val rawCoined = lexDecoder.decode(restartSession.raw, restartSession.generation)
            check(rawCoined.first().text == "行陈格")
            restartSession.accept(restartSession.generation, rawCoined)
            check(restartSession.allChoices.first().text == "星辰阁" && restartSession.allChoices.first().consumed == 10)
            check(restartSession.allChoices.any { it.text == "星辰" && it.consumed == 8 })
            check(restartSession.chooseAt(0))

            // Existing lower-freq word "露营" is smoothly boosted above "录影"
            restartSession.reset()
            for (ch in "luying") restartSession.type(ch.toString())
            val rawCamp = lexDecoder.decode(restartSession.raw, restartSession.generation)
            check(rawCamp.first().text == "录影")
            restartSession.accept(restartSession.generation, rawCamp)
            check(restartSession.allChoices.first().text == "露营")
            // Secure mode suppresses boost
            val secureBoosted = UserLexiconBridge.apply(restarted, "luying", rawCamp, restartSession.generation, secure = true)
            check(secureBoosted.first().text == "录影")
            check(restarted.learnedWords("juemici", 6).isEmpty())

            // Post-commit association after committing "周末" merges learned "露营" at #1 ahead of assoc-zh
            restartSession.reset()
            for (ch in "zhoumo") restartSession.type(ch.toString())
            restartSession.accept(restartSession.generation, lexDecoder.decode(restartSession.raw, restartSession.generation))
            check(restartSession.chooseAt(0)) // commits "周末", sets previous = "周末"
            restartSession.accept(restartSession.generation, lexDecoder.next(restartSession.previous, restartSession.generation))
            check(restartSession.allChoices.map { it.text } == listOf("露营", "愉快", "加班"))

            // Cursor-context association after "明天周末" surfaces learned "露营" ahead of assoc-zh, deduplicated
            val tail = PinyinDecoder.extractHanTail("明天周末")
            check(tail == "明天周末")
            val learnedAssoc = restarted.associations(tail, 16)
            check(learnedAssoc.first() == "露营" && "绝密词" !in learnedAssoc)
            val ctxHits = lexDecoder.nextForContext(tail, 77L, extra = learnedAssoc, limit = 16)
            check(ctxHits.map { it.text } == listOf("露营", "愉快", "加班"))

            // Pending sync round-trip: pendingSyncEntries -> markSynced -> empty across restart
            val pending = restarted.pendingSyncEntries(16)
            val pendingTexts = pending.map { it.text }.toSet()
            check("露营" in pendingTexts && "星辰阁" in pendingTexts && "星野营" in pendingTexts && "绝密词" !in pendingTexts)
            check(pending.first { it.text == "星辰阁" }.pinyin == "xingchenge")
            restarted.markSynced(pending)
            check(restarted.pendingSyncEntries(16).isEmpty())
            val afterSync = UserLexiconStore(lexDir)
            check(afterSync.pendingSyncEntries(16).isEmpty())
            println("UserLexiconStore end-to-end learning, boost, association & sync tests passed")
        } finally {
            lexDir.deleteRecursively()
        }
    }

    // Zero-copy PinyinPack.compareKeyAt consistency & UserLexiconStore COW concurrency, short/prefix recall, debounce + flush tests
    run {
        val zeroPackBytes = buildMpy1(
            personal = false,
            revision = 1L,
            inputWords = listOf(
                BuildWord("向量数据库", 50000, listOf("xiangliangshujuku" to "xlsjk")),
                BuildWord("想", 90000, listOf("xiang" to "x")),
                BuildWord("北京", 80000, listOf("beijing" to "bj")),
                BuildWord("北京大学", 75000, listOf("beijingdaxue" to "bjdx")),
                BuildWord("北极", 60000, listOf("beiji" to "bj")),
                BuildWord("西安", 70000, listOf("xian" to "xa")),
                BuildWord("先", 85000, listOf("xian" to "x"))
            )
        )
        val zeroPack = PinyinPack(ByteBuffer.wrap(zeroPackBytes), personal = false)
        // Verify compareKeyAt ordering matches expected exact/prefix/missing lookups for both full and short tables
        val xiangBytes = "xiang".toByteArray(Charsets.US_ASCII)
        val beijBytes = "beij".toByteArray(Charsets.US_ASCII)
        val zzzBytes = "zzz".toByteArray(Charsets.US_ASCII)
        val bjBytes = "bj".toByteArray(Charsets.US_ASCII)
        check(zeroPack.compareKeyAt(0, zzzBytes, abbreviated = false) < 0)
        check(zeroPack.lookup("beijing", false).exact.map { it.text } == listOf("北京"))
        check(zeroPack.lookup("beij", false).exact.isEmpty())
        check(zeroPack.lookup("beij", false).prefix.map { it.text }.toSet() == setOf("北京", "北京大学", "北极"))
        check(zeroPack.lookup("bj", true).exact.map { it.text }.toSet() == setOf("北京", "北极"))
        check(zeroPack.lookup("bj", true).prefix.map { it.text } == listOf("北京大学"))
        check(zeroPack.lookup("bj", true, complete = false).prefix.isEmpty())
        check(zeroPack.lookup("", false).exact.isEmpty() && zeroPack.lookup("", false).prefix.size == 7)
        check(zeroPack.lookup("nonexistent", false).let { !it.exists && it.exact.isEmpty() && it.prefix.isEmpty() })
        check(zeroPack.lookup("beij\u00e9", false).let { !it.exists && it.exact.isEmpty() && it.prefix.isEmpty() })
        // Direct compareKeyAt check against matching prefix slice without copying buffer
        var foundExactBeij = false
        for (i in 0 until 7) {
            if (zeroPack.compareKeyAt(i, beijBytes, abbreviated = false) == 0) foundExactBeij = true
        }
        check(!foundExactBeij)
        var foundExactXiang = false
        for (i in 0 until 7) {
            if (zeroPack.compareKeyAt(i, xiangBytes, abbreviated = false) == 0) foundExactXiang = true
        }
        check(foundExactXiang)
        var foundShortBj = 0
        for (i in 0 until 7) {
            if (zeroPack.compareKeyAt(i, bjBytes, abbreviated = true) == 0) foundShortBj++
        }
        check(foundShortBj == 2)
        // Cross-check zero-copy lookup against the fixture base pack for dozens of queries
        val zeroDec = PinyinDecoder(base, null)
        for (q in listOf("nihao", "nh", "beij", "beijing", "bjdx", "ceshi", "daxue", "gyy", "z", "zz", "a")) {
            val m = base.lookup(q, q.length <= 4)
            check(m.exists == (m.exact.isNotEmpty() || m.prefix.isNotEmpty()))
            if (q == "nihao") check(m.exact.any { it.text == "你好" })
        }
        check(zeroDec.decode("nihao", 1).first().text == "你好")

        val cowDir = Files.createTempDirectory("mypeless-userlex-cow").toFile()
        try {
            val store = UserLexiconStore(cowDir)
            // Short (简拼) & prefix recall: learn "xiangliangshujuku" -> "向量数据库"
            store.recordCommit("向量数据库", "xiangliangshujuku", prevContext = "部署", secure = false)
            store.recordCommit("向量数据库", "xiangliangshujuku", prevContext = "部署", secure = false)
            check(store.learnedExactWords("xiangliangshujuku", 4) == listOf("向量数据库"))
            check(store.learnedShortWords("xlsjk", 4) == listOf("向量数据库"))
            check(store.learnedPrefixWords("xiangliang", 4) == listOf("向量数据库"))
            check(store.learnedWords("xlsjk", 4) == listOf("向量数据库"))
            check(store.learnedWords("xiangliang", 4) == listOf("向量数据库"))
            check(store.associations("部署", 4) == listOf("向量数据库"))

            // Apostrophe-separated reading yields initials "xa"
            store.recordCommit("西安", "xi'an", prevContext = null, secure = false)
            check(store.learnedShortWords("xa", 4) == listOf("西安"))

            // Verify UserLexiconBridge injects short/prefix hits cleanly without hijacking #1 exact match
            val bridgedShort = UserLexiconBridge.apply(store, "xlsjk", emptyList(), generation = 5L)
            check(bridgedShort.firstOrNull()?.text == "向量数据库" && bridgedShort.first().consumed == 5)
            val bridgedPrefix = UserLexiconBridge.apply(
                store,
                "xiang",
                listOf(Candidate("想", 5, "想", 5L), Candidate("香", 5, "香", 5L)),
                generation = 5L
            )
            check(bridgedPrefix.first().text == "想") { "Prefix hit must not hijack #1 exact match: $bridgedPrefix" }
            check(bridgedPrefix.any { it.text == "向量数据库" && it.consumed == 5 })

            // Verify explicit flush persists immediately
            store.flush()
            val reloaded = UserLexiconStore(cowDir)
            check(reloaded.learnedExactWords("xiangliangshujuku", 4) == listOf("向量数据库"))
            check(reloaded.learnedShortWords("xlsjk", 4) == listOf("向量数据库"))
            check(reloaded.learnedPrefixWords("xiangliang", 4) == listOf("向量数据库"))
            check(reloaded.learnedShortWords("xa", 4) == listOf("西安"))

            // Verify 800ms debounce auto-writes to disk without manual flush()
            store.recordCommit("防抖词", "fangdouci", prevContext = null, secure = false)
            val immediateReload = UserLexiconStore(cowDir)
            check(immediateReload.learnedExactWords("fangdouci", 4).isEmpty())
            Thread.sleep(1150L)
            val afterDebounce = UserLexiconStore(cowDir)
            check(afterDebounce.learnedExactWords("fangdouci", 4) == listOf("防抖词"))
            check(afterDebounce.learnedShortWords("fdc", 4) == listOf("防抖词"))

            // Concurrent COW stress test: 6 readers + 2 writers hammering lock-free snapshot & flush
            val errors = java.util.concurrent.CopyOnWriteArrayList<Throwable>()
            val stop = java.util.concurrent.atomic.AtomicBoolean(false)
            val readers = (0 until 6).map { idx ->
                Thread {
                    try {
                        while (!stop.get()) {
                            store.learnedWords("xlsjk", 4)
                            store.learnedWords("xiangliang", 4)
                            store.boostCandidates("xiangliangshujuku", listOf("向量数据库" to 100, "其他" to 90))
                            store.associations("部署", 4)
                            if (idx == 0) Thread.yield()
                        }
                    } catch (t: Throwable) {
                        errors.add(t)
                    }
                }.apply { start() }
            }
            val writers = (0 until 2).map { wIdx ->
                Thread {
                    try {
                        repeat(60) { i ->
                            store.recordCommit("并发词${wIdx}_$i", "bingfaci", prevContext = "部署", secure = false)
                            if (i % 15 == 0) store.flush()
                        }
                    } catch (t: Throwable) {
                        errors.add(t)
                    }
                }.apply { start() }
            }
            writers.forEach { it.join() }
            stop.set(true)
            readers.forEach { it.join() }
            store.flush()
            check(errors.isEmpty()) { "COW concurrency errors: $errors" }
            check(store.learnedExactWords("bingfaci", 200).size == 120)
            println("PinyinPack zero-copy lookup & UserLexiconStore COW/short/prefix/debounce tests passed")
        } finally {
            cowDir.deleteRecursively()
        }
    }

    // SyncedClipboardStore shared persistence, 64KB cap, 5-min TTL, markConsumed dedup, concurrency & capsule label
    run {
        val clipDir = Files.createTempDirectory("mypeless-synced-clip-test").toFile()
        try {
            val store = SyncedClipboardStore(clipDir)
            val t0 = 1_700_000_000_000L
            check(store.activeOffer(t0) == null)

            // Reject blank and >64KB payloads
            check(!store.save(SyncedClipboardStore.Item(id = "b1", sha256 = "s", text = "", createdAtMs = t0), notify = false))
            check(!store.save(SyncedClipboardStore.Item(id = "b2", sha256 = "s", text = " \n\t ", createdAtMs = t0), notify = false))
            val exact64K = "a".repeat(SyncedClipboardStore.MAX_TEXT_BYTES)
            val over64K = exact64K + "b"
            check(!store.save(SyncedClipboardStore.Item(id = "big", sha256 = "", text = over64K, createdAtMs = t0), notify = false))
            check(store.activeOffer(t0) == null)

            // Exact 64KB accepted; subsequent oversized write does not clobber
            check(store.save(SyncedClipboardStore.Item(id = "ok64", sha256 = "", text = exact64K, originName = "MacBook", createdAtMs = t0), notify = false))
            val offer64 = store.activeOffer(t0 + 1000L)
            check(offer64 != null && offer64.text.encodeToByteArray().size == SyncedClipboardStore.MAX_TEXT_BYTES)
            check(offer64.sha256 == SyncedClipboardStore.sha256Hex(exact64K))
            check(!store.save(SyncedClipboardStore.Item(id = "over2", sha256 = "", text = over64K, createdAtMs = t0 + 2000L), notify = false))
            check(store.activeOffer(t0 + 2000L)?.id == "ok64")

            // Full JSON round-trip with quotes, backslashes, newlines, CJK & emoji across restart
            val tricky = "第一行 \"quote\" \\ path\n第二行\t🚀 https://example.com/?a=1&b=2"
            val sha = SyncedClipboardStore.sha256Hex(tricky)
            var notified = 0
            val listener: () -> Unit = { notified++ }
            SyncedClipboardStore.addListener(listener)
            try {
                check(
                    store.save(
                        SyncedClipboardStore.Item(
                            id = "sync-1",
                            sha256 = sha,
                            text = tricky,
                            preview = "",
                            originName = "Evan's Mac",
                            createdAtMs = t0
                        ),
                        notify = true
                    )
                )
            } finally {
                SyncedClipboardStore.removeListener(listener)
            }
            check(notified == 1)

            val rawJson = store.file.readText(Charsets.UTF_8)
            for (field in listOf("\"id\":", "\"sha256\":", "\"text\":", "\"preview\":", "\"originName\":", "\"createdAtMs\":", "\"consumedSha256\":")) {
                check(rawJson.contains(field))
            }

            val restarted = SyncedClipboardStore(clipDir)
            val active1 = restarted.activeOffer(t0 + 299_999L)
            check(active1 != null && active1.id == "sync-1" && active1.text == tricky && active1.originName == "Evan's Mac")
            check(active1.remainingMs(t0 + 299_999L) == 1L)

            // 5-minute TTL (300_000ms) expiration
            check(restarted.activeOffer(t0 + 300_000L) == null)
            check(restarted.activeOffer(t0 + 300_001L) == null)
            check(!active1.isExpired(t0 + 299_999L))
            check(active1.isExpired(t0 + 300_000L))

            // markConsumed persists & suppresses duplicate save of same sha256
            restarted.markConsumed(sha)
            check(restarted.activeOffer(t0 + 1000L) == null)
            check(SyncedClipboardStore(clipDir).activeOffer(t0 + 1000L) == null)
            check(
                store.save(
                    SyncedClipboardStore.Item(
                        id = "sync-1-dup",
                        sha256 = sha,
                        text = tricky,
                        originName = "Evan's Mac",
                        createdAtMs = t0 + 5000L
                    ),
                    notify = false
                )
            )
            check(SyncedClipboardStore(clipDir).activeOffer(t0 + 6000L) == null)

            // Different sha256 becomes active immediately
            val nextText = "验证码 492018"
            check(
                store.save(
                    SyncedClipboardStore.Item(
                        id = "sync-2",
                        sha256 = SyncedClipboardStore.sha256Hex(nextText),
                        text = nextText,
                        originName = "Mac",
                        createdAtMs = t0 + 10_000L
                    ),
                    notify = false
                )
            )
            check(SyncedClipboardStore(clipDir).activeOffer(t0 + 11_000L)?.text == nextText)

            // UTF-8 safe capping and capsule label formatting
            val capped = SyncedClipboardStore.capUtf8("你好世界", maxBytes = 7)
            check(capped == "你好" && capped.encodeToByteArray().size == 6)
            check(SyncedClipboardStore.formatCapsuleLabel("", "  hello\nworld ") == "📋 Mac: hello world")
            val longLabel = SyncedClipboardStore.formatCapsuleLabel(
                "Mac",
                "这是一段非常长非常长来自电脑剪贴板的同步文本预览内容用来测试单行截断效果",
                maxPreviewChars = 16
            )
            check(longLabel.startsWith("📋 Mac: ") && longLabel.endsWith("…"))

            // Concurrent save/read stress check
            val threads = (0 until 12).map { idx ->
                Thread {
                    val s = SyncedClipboardStore(clipDir)
                    s.save(
                        SyncedClipboardStore.Item(
                            id = "c-$idx",
                            sha256 = "",
                            text = "concurrent #$idx",
                            originName = "Mac",
                            createdAtMs = t0 + idx * 10L
                        ),
                        notify = false
                    )
                    s.activeOffer(t0 + 5000L)
                }.apply { start() }
            }
            threads.forEach { it.join() }
            val finalConc = SyncedClipboardStore(clipDir).activeOffer(t0 + 5000L)
            check(finalConc != null && finalConc.text.startsWith("concurrent #"))
            println("SyncedClipboardStore persistence, TTL, dedup, concurrency & capsule label tests passed")
        } finally {
            clipDir.deleteRecursively()
        }
    }
    run {
        // Multi-IP host route merge regression: late slow/cross-subnet IP must never overwrite faster/same-subnet IP.
        val comparator = compareBy<RouteSample>(
            { if (it.sameSubnet) 0 else 1 },
            { it.latency }
        )
        fun mergeRefreshed(refreshed: List<RouteSample>): List<RouteSample> =
            refreshed.groupBy { it.id }.values.mapNotNull { group -> group.minWithOrNull(comparator) }

        val fastSame = RouteSample("host-a", "10.1.0.99", sameSubnet = true, latency = 2L)
        val slowOther = RouteSample("host-a", "192.168.50.50", sameSubnet = false, latency = 18L)
        val fastOther = RouteSample("host-a", "100.64.0.251", sameSubnet = false, latency = 1L)
        val slowerSame = RouteSample("host-a", "10.1.0.100", sameSubnet = true, latency = 12L)
        val otherHost = RouteSample("host-b", "192.168.50.80", sameSubnet = false, latency = 9L)

        // Late-arriving slow IP does not overwrite earlier fast same-subnet IP.
        val merged1 = mergeRefreshed(listOf(fastSame, slowOther, otherHost))
        check(merged1.first { it.id == "host-a" }.ip == "10.1.0.99")
        check(merged1.first { it.id == "host-b" }.ip == "192.168.50.80")

        // Same-subnet wins over lower-latency non-same-subnet IP even when arriving later.
        val merged2 = mergeRefreshed(listOf(fastOther, fastSame))
        check(merged2.single().ip == "10.1.0.99")

        // Among same-subnet IPs, lower latency wins regardless of arrival order.
        val merged3 = mergeRefreshed(listOf(slowerSame, fastSame))
        check(merged3.single().ip == "10.1.0.99")
        val merged4 = mergeRefreshed(listOf(fastSame, slowerSame))
        check(merged4.single().ip == "10.1.0.99")
        println("Android multi-IP route merge regression tests passed")
    }
    println("MPY1, MPA1, bilingual multi-pack decoder, session and storage checks passed")
}

private fun testPreeditCursorEditing(decoder: PinyinDecoder) {
    val writes = mutableListOf<String>()
    var deleteCalls = 0
    val s = PinyinSession(
        commit = { writes.add(it); true },
        delete = { deleteCalls++ },
        enter = { writes.add("ENTER") },
        overflow = {}
    )
    fun query() {
        val choices = if (s.composing) decoder.decode(s.raw, s.generation, s.previous) else decoder.next(s.previous, s.generation)
        s.accept(s.generation, choices)
    }

    // 1. Bidirectional displayCursorOffset / rawOffsetForDisplay mapping
    check(PinyinSession.displayCursorOffset(0, "") == 0)
    check(PinyinSession.rawOffsetForDisplay(0, "", 0) == 0)
    check(PinyinSession.rawOffsetForDisplay(5, "ni hao", 5) == 4)
    check(PinyinSession.rawOffsetForDisplay(99, "ni hao", 5) == 5)
    check(PinyinSession.rawOffsetForDisplay(-3, "ni hao", 5) == 0)
    check(PinyinSession.displayCursorOffset(-1, "ni hao") == 0)
    check(PinyinSession.displayCursorOffset(99, "ni hao") == 6)

    val mappingSamples = listOf(
        "ni",
        "nihao",
        "beijingdaxue",
        "xi'an",
        "woxiangxi'an",
        "shenme",
        "womengjintian"
    )
    for (raw in mappingSamples) {
        val formatted = PinyinDecoder.formatPreedit(raw)
        check(PinyinSession.displayCursorOffset(0, formatted) == 0) { "raw=$raw fmt=$formatted" }
        check(PinyinSession.displayCursorOffset(raw.length, formatted) == formatted.length) { "raw=$raw fmt=$formatted" }
        for (r in 0..raw.length) {
            val d = PinyinSession.displayCursorOffset(r, formatted)
            check(d in 0..formatted.length) { "Out of range d=$d for raw=$raw r=$r" }
            val back = PinyinSession.rawOffsetForDisplay(d, formatted, raw.length)
            check(back == r) { "Round-trip failed for raw=$raw fmt=$formatted: r=$r -> d=$d -> back=$back" }
        }
    }

    // Explicit space-skipping checks on "ni hao" and apostrophe "xi'an"
    check(PinyinDecoder.formatPreedit("nihao") == "ni hao")
    check(PinyinSession.displayCursorOffset(2, "ni hao") == 2) // "ni| hao"
    check(PinyinSession.displayCursorOffset(3, "ni hao") == 4) // "ni h|ao"
    check(PinyinSession.rawOffsetForDisplay(2, "ni hao", 5) == 2)
    check(PinyinSession.rawOffsetForDisplay(3, "ni hao", 5) == 2)
    check(PinyinSession.rawOffsetForDisplay(4, "ni hao", 5) == 3)
    check(PinyinDecoder.formatPreedit("xi'an") == "xi'an")
    check(PinyinSession.displayCursorOffset(2, "xi'an") == 2)
    check(PinyinSession.displayCursorOffset(3, "xi'an") == 3)
    check(PinyinSession.rawOffsetForDisplay(3, "xi'an", 5) == 3)

    // 2. Middle insertion: sh|nme + 'e' -> shenme
    "shnme".forEach { s.type(it.toString()) }
    check(s.raw == "shnme" && s.cursorOffset == 5 && s.isCursorAtEnd)
    val genBeforeMove = s.generation
    check(s.setCursor(2))
    check(s.cursorOffset == 2 && !s.isCursorAtEnd)
    check(s.generation == genBeforeMove && s.raw == "shnme") // move must not re-decode
    check(!s.setCursor(2)) // already at 2
    check(s.moveCursor(-5) && s.cursorOffset == 0)
    check(s.setCursor(2))
    s.type("e")
    check(s.raw == "shenme" && s.cursorOffset == 3 && !s.isCursorAtEnd) { "Got raw=${s.raw} cursor=${s.cursorOffset}" }
    check(s.generation == genBeforeMove + 1)

    // 3. Middle backspace: womeng|jintian -> womenjintian
    s.reset()
    check(s.cursorOffset == 0 && s.isCursorAtEnd)
    "womengjintian".forEach { s.type(it.toString()) }
    check(s.cursorOffset == 13 && s.isCursorAtEnd)
    check(s.setCursor(6))
    s.backspace()
    check(s.raw == "womenjintian" && s.cursorOffset == 5 && !s.isCursorAtEnd) { "Got raw=${s.raw} cursor=${s.cursorOffset}" }

    // 4. Backspace at cursorOffset == 0 is a strict no-op (no session clear, no host delete)
    s.reset()
    "nihao".forEach { s.type(it.toString()) }
    val genAtZero = s.generation
    check(s.setCursor(0))
    check(s.cursorOffset == 0)
    check(!s.moveCursor(-1)) // already at start
    s.backspace()
    check(s.raw == "nihao" && s.cursorOffset == 0 && s.composing && s.generation == genAtZero && deleteCalls == 0)

    // 5. moveCursor boundaries and apostrophe insertion in middle
    check(s.setCursor(999))
    check(s.cursorOffset == 5 && s.isCursorAtEnd)
    check(!s.moveCursor(1))
    check(s.moveCursor(-2) && s.cursorOffset == 3)
    s.reset()
    "xian".forEach { s.type(it.toString()) }
    check(s.setCursor(2))
    s.type("'")
    check(s.raw == "xi'an" && s.cursorOffset == 3)
    // Reject leading or adjacent apostrophe into raw (falls through to settle + commit)
    s.setCursor(0)
    writes.clear()
    s.type("'")
    check(!s.composing && writes.last() == "'")
    s.reset()
    "xi'an".forEach { s.type(it.toString()) }
    s.setCursor(2)
    writes.clear()
    s.type("'")
    check(!s.composing && writes.last() == "'")

    // 6. choose() cursor behavior + fullDisplayCursorOffset / rawOffsetForFullDisplay with selected prefix
    s.reset()
    "bei'jing".forEach { s.type(it.toString()) }
    query()
    val bei = s.visible.last() // "北" consuming "bei'" (or "bei")
    // Case A: cursor at end -> placed at end of remaining raw
    check(s.choose(bei))
    check(s.selectedText == bei.text && s.raw.isNotEmpty() && s.cursorOffset == s.raw.length && s.isCursorAtEnd)
    val prefixLen = s.selectedText.length + 1
    val fullFmt = s.preview
    check(fullFmt.startsWith("${s.selectedText} "))
    check(s.fullDisplayCursorOffset() == fullFmt.length)
    check(s.rawOffsetForFullDisplay(0) == 0) // inside selected prefix -> clamp to 0
    check(s.rawOffsetForFullDisplay(s.selectedText.length) == 0)
    check(s.rawOffsetForFullDisplay(prefixLen) == 0)
    check(s.rawOffsetForFullDisplay(fullFmt.length) == s.raw.length)

    // After moving cursor into raw after choose(), backspace deletes raw char instead of popping selected
    check(s.setCursor(1))
    val rawBeforeDel = s.raw
    val selBeforeDel = s.selectedText
    s.backspace()
    check(s.selectedText == selBeforeDel && s.raw == rawBeforeDel.drop(1) && s.cursorOffset == 0)
    // Backspace again at cursorOffset == 0 with non-empty selected -> strict no-op
    val rawAtZero = s.raw
    s.backspace()
    check(s.selectedText == selBeforeDel && s.raw == rawAtZero && s.cursorOffset == 0 && deleteCalls == 0)

    // Case B: cursor <= consumed -> placed at end of remaining raw
    s.reset()
    "bei'jing".forEach { s.type(it.toString()) }
    query()
    val beiB = s.visible.last()
    check(s.setCursor(1)) // <= consumed
    check(s.choose(beiB))
    check(s.cursorOffset == s.raw.length && s.isCursorAtEnd)

    // Case C: cursor > consumed (inside remaining raw) -> oldCursor - consumed
    s.reset()
    "bei'jing".forEach { s.type(it.toString()) }
    query()
    val beiC = s.visible.last()
    val oldCursor = beiC.consumed + 2
    check(oldCursor < s.raw.length)
    check(s.setCursor(oldCursor))
    check(s.choose(beiC))
    check(s.cursorOffset == 2) { "Expected 2 after consuming ${beiC.consumed} from cursor $oldCursor, got ${s.cursorOffset}" }

    // Case D: undo pop when raw is empty or undo is freshly true
    s.reset()
    "bei'jing".forEach { s.type(it.toString()) }
    query()
    check(s.choose(s.visible.last()))
    s.backspace() // undo is true immediately after choose
    check(s.selectedText.isEmpty() && s.raw == "bei'jing" && s.cursorOffset == s.raw.length)

    // Case E: full consume resets cursorOffset to 0
    s.reset()
    "nihao".forEach { s.type(it.toString()) }
    query()
    check(s.choose(s.visible.first { it.consumed == s.raw.length }))
    check(!s.composing && s.cursorOffset == 0)

    // 7. onUpdateSelection composing-span classification (head / mid / end / outside / selection)
    val start = 10
    val len = 6 // e.g. "ni hao"
    val end = start + len
    // Head (cursor expected at end)
    check(ComposingSelectionPolicy.classify(true, start, start, start, end, len, expectedCursorOffset = len) == ComposingSelectionStatus.IN_SPAN_MOVED)
    check(ComposingSelectionPolicy.classify(true, start, start, start, end, len, expectedCursorOffset = 0) == ComposingSelectionStatus.IN_SPAN_AT_CURSOR)
    check(ComposingSelectionPolicy.isInsideComposingSpan(true, start, start, start, end, len))
    // Middle
    check(ComposingSelectionPolicy.classify(true, start + 3, start + 3, start, end, len, expectedCursorOffset = len) == ComposingSelectionStatus.IN_SPAN_MOVED)
    check(ComposingSelectionPolicy.classify(true, start + 3, start + 3, start, end, len, expectedCursorOffset = 3) == ComposingSelectionStatus.IN_SPAN_AT_CURSOR)
    check(ComposingSelectionPolicy.isInsideComposingSpan(true, start + 3, start + 3, start, end, len))
    // End
    check(ComposingSelectionPolicy.classify(true, end, end, start, end, len, expectedCursorOffset = len) == ComposingSelectionStatus.IN_SPAN_AT_CURSOR)
    check(ComposingSelectionPolicy.classify(true, end, end, start, end, len, expectedCursorOffset = 2) == ComposingSelectionStatus.IN_SPAN_MOVED)
    check(ComposingSelectionPolicy.isInsideComposingSpan(true, end, end, start, end, len))
    // Outside (before, after, no candidates, length mismatch, inactive)
    check(ComposingSelectionPolicy.classify(true, start - 1, start - 1, start, end, len) == ComposingSelectionStatus.OUTSIDE)
    check(ComposingSelectionPolicy.classify(true, end + 1, end + 1, start, end, len) == ComposingSelectionStatus.OUTSIDE)
    check(ComposingSelectionPolicy.classify(true, start, start, -1, -1, len) == ComposingSelectionStatus.OUTSIDE)
    check(ComposingSelectionPolicy.classify(true, start + 2, start + 2, start, end - 1, len) == ComposingSelectionStatus.OUTSIDE)
    check(ComposingSelectionPolicy.classify(false, start + 2, start + 2, start, end, len) == ComposingSelectionStatus.OUTSIDE)
    check(!ComposingSelectionPolicy.isInsideComposingSpan(true, start - 1, start - 1, start, end, len))
    check(!ComposingSelectionPolicy.isInsideComposingSpan(true, end + 1, end + 1, start, end, len))
    // Non-empty selection inside span -> OUTSIDE
    check(ComposingSelectionPolicy.classify(true, start + 1, start + 4, start, end, len) == ComposingSelectionStatus.OUTSIDE)
    check(!ComposingSelectionPolicy.isInsideComposingSpan(true, start + 1, start + 4, start, end, len))

    println("In-preedit cursor editing & composing selection policy tests passed")
}

private fun makeSyntheticBaseBytes(magic: String, size: Int, seed: Int): ByteArray {
    val out = ByteArray(size)
    magic.toByteArray(Charsets.US_ASCII).copyInto(out, 0)
    var x = seed
    for (i in 4 until size) {
        x = (x * 1103515245 + 12345) and 0x7fffffff
        out[i] = (x ushr 16).toByte()
    }
    return out
}

private fun testBasePackSync() {
    // 1. Manifest JSON parsing, serialization round-trip, and strict whitelist validation
    val zhBytes = makeSyntheticBaseBytes("MPY1", 70 * 1024 + 37, 11) // > 64 KiB to test multi-chunk streaming
    val enBytes = makeSyntheticBaseBytes("MPY1", 4 * 1024 + 13, 29)
    val assocBytes = makeSyntheticBaseBytes("MPA1", 2 * 1024 + 7, 47)

    val zhEntry = BasePackEntry(
        id = "base-zh",
        file = "base-zh.pack",
        format = "mpy1",
        bytes = zhBytes.size.toLong(),
        sha256 = IMEPackStore.sha256Hex(zhBytes),
        path = "/api/compute/ime/packs/base-zh.pack"
    )
    val enEntry = BasePackEntry(
        id = "base-en",
        file = "base-en.pack",
        format = "mpy1",
        bytes = enBytes.size.toLong(),
        sha256 = IMEPackStore.sha256Hex(enBytes),
        path = "/api/compute/ime/packs/base-en.pack"
    )
    val assocEntry = BasePackEntry(
        id = "assoc-zh",
        file = "assoc-zh.pack",
        format = "mpa1",
        bytes = assocBytes.size.toLong(),
        sha256 = IMEPackStore.sha256Hex(assocBytes),
        path = "/api/compute/ime/packs/assoc-zh.pack"
    )
    val validManifest = BasePackManifest(
        schema = 1,
        version = "v2-20261231-full",
        tier = "full",
        packs = listOf(zhEntry, enEntry, assocEntry)
    )
    val serialized = IMEPackStore.serializeBasePackManifest(validManifest)
    val parsed = IMEPackStore.parseBasePackManifest(serialized)
    check(parsed == validManifest) { "Manifest round-trip mismatch: $parsed != $validManifest" }

    // Realistic full pack sizes contract check
    val contractJson = """
        {
          "schema": 1,
          "version": "v2-test",
          "tier": "full",
          "packs": [
            {"id": "base-zh", "file": "base-zh.pack", "format": "mpy1", "bytes": 36616411, "sha256": "${"a".repeat(64)}", "path": "/api/compute/ime/packs/base-zh.pack"},
            {"id": "base-en", "file": "base-en.pack", "format": "mpy1", "bytes": 5991066, "sha256": "${"b".repeat(64)}", "path": "/api/compute/ime/packs/base-en.pack"},
            {"id": "assoc-zh", "file": "assoc-zh.pack", "format": "mpa1", "bytes": 3782926, "sha256": "${"c".repeat(64)}", "path": "/api/compute/ime/packs/assoc-zh.pack"}
          ]
        }
    """.trimIndent()
    val contractParsed = IMEPackStore.parseBasePackManifest(contractJson)
    check(contractParsed.schema == 1 && contractParsed.tier == "full" && contractParsed.packs.size == 3)

    // Invalid schema, tier, version, count, duplicate id
    rejected { IMEPackStore.parseBasePackManifest(contractJson.replace("\"schema\": 1", "\"schema\": 2")) }
    rejected { IMEPackStore.parseBasePackManifest(contractJson.replace("\"tier\": \"full\"", "\"tier\": \"seed\"")) }
    rejected { IMEPackStore.parseBasePackManifest(contractJson.replace("\"version\": \"v2-test\"", "\"version\": \"\"")) }
    rejected { IMEPackStore.parseBasePackManifest(contractJson.replace("\"version\": \"v2-test\"", "\"version\": \"bad version\"")) }
    rejected { IMEPackStore.validateBasePackManifest(validManifest.copy(packs = listOf(zhEntry, enEntry))) }
    rejected { IMEPackStore.validateBasePackManifest(validManifest.copy(packs = listOf(zhEntry, zhEntry, assocEntry))) }

    // Invalid id, path traversal, format mismatch, oversized/undersized bytes, invalid sha256
    rejected { IMEPackStore.validateBasePackEntry(zhEntry.copy(id = "extra", file = "extra.pack", path = "/api/compute/ime/packs/extra.pack")) }
    rejected { IMEPackStore.validateBasePackEntry(zhEntry.copy(file = "../base-zh.pack")) }
    rejected { IMEPackStore.validateBasePackEntry(zhEntry.copy(path = "/api/compute/ime/packs/../base-zh.pack")) }
    rejected { IMEPackStore.validateBasePackEntry(zhEntry.copy(path = "/other/base-zh.pack")) }
    rejected { IMEPackStore.validateBasePackEntry(zhEntry.copy(format = "mpa1")) }
    rejected { IMEPackStore.validateBasePackEntry(assocEntry.copy(format = "mpy1")) }
    rejected { IMEPackStore.validateBasePackEntry(zhEntry.copy(bytes = IMEPackStore.BASE_ZH_MAX_BYTES + 1L)) }
    rejected { IMEPackStore.validateBasePackEntry(enEntry.copy(bytes = IMEPackStore.BASE_EN_MAX_BYTES + 1L)) }
    rejected { IMEPackStore.validateBasePackEntry(assocEntry.copy(bytes = IMEPackStore.BASE_ASSOC_MAX_BYTES + 1L)) }
    rejected { IMEPackStore.validateBasePackEntry(zhEntry.copy(bytes = 95L)) }
    rejected { IMEPackStore.validateBasePackEntry(assocEntry.copy(bytes = 63L)) }
    rejected { IMEPackStore.validateBasePackEntry(zhEntry.copy(sha256 = "A".repeat(64))) }
    rejected { IMEPackStore.validateBasePackEntry(zhEntry.copy(sha256 = "a".repeat(63))) }
    rejected { IMEPackStore.validateBasePackEntry(zhEntry.copy(sha256 = "g".repeat(64))) }

    // Strict JSON parser rejections (trailing chars, duplicate key, float bytes)
    rejected { IMEPackStore.parseBasePackManifest("$serialized {}") }
    rejected { IMEPackStore.parseBasePackManifest(contractJson.replace("\"schema\": 1,", "\"schema\": 1, \"schema\": 1,")) }
    rejected { IMEPackStore.parseBasePackManifest(contractJson.replace("36616411", "36616411.5")) }

    // 2. Streaming 64 KiB verifyBasePackFile + atomic commitBasePackFile / commitBaseManifest
    val root = Files.createTempDirectory("ime-base-sync-test").toFile()
    try {
        val store = IMEPackStore(root) { from, to ->
            Files.move(File(from).toPath(), File(to).toPath(), StandardCopyOption.REPLACE_EXISTING)
        }
        check(store.installedBaseManifest() == null)
        check(store.baseFingerprint().isEmpty())

        val zhPart = store.basePackPartFile("base-zh")
        val enPart = store.basePackPartFile("base-en")
        val assocPart = store.basePackPartFile("assoc-zh")
        store.baseDir.mkdirs()

        // Valid MPY1 (> 64 KiB) & MPA1 pass
        zhPart.writeBytes(zhBytes)
        enPart.writeBytes(enBytes)
        assocPart.writeBytes(assocBytes)
        check(store.verifyBasePackFile(zhPart, zhEntry))
        check(store.verifyBasePackFile(enPart, enEntry))
        check(store.verifyBasePackFile(assocPart, assocEntry))

        // Corrupt byte past 64 KiB boundary rejected
        val corruptPast64k = zhBytes.clone()
        corruptPast64k[65536 + 5] = corruptPast64k[65536 + 5].toInt().inv().toByte()
        val badFile = File(store.baseDir, "bad-zh.pack.part")
        badFile.writeBytes(corruptPast64k)
        check(!store.verifyBasePackFile(badFile, zhEntry))
        rejected { store.commitBasePackFile(badFile, zhEntry) }

        // Wrong magic rejected even if sha256 matches
        val wrongMagic = zhBytes.clone()
        "MPA1".toByteArray(Charsets.US_ASCII).copyInto(wrongMagic, 0)
        badFile.writeBytes(wrongMagic)
        check(!store.verifyBasePackFile(badFile, zhEntry.copy(sha256 = IMEPackStore.sha256Hex(wrongMagic))))

        // Wrong sha256 rejected
        check(!store.verifyBasePackFile(zhPart, zhEntry.copy(sha256 = "0".repeat(64))))

        // Truncated / extended length rejected
        badFile.writeBytes(zhBytes.copyOf(zhBytes.size - 1))
        check(!store.verifyBasePackFile(badFile, zhEntry))
        badFile.writeBytes(zhBytes + byteArrayOf(0))
        check(!store.verifyBasePackFile(badFile, zhEntry))
        badFile.delete()

        // Cannot commit manifest before all 3 packs exist
        rejected { store.commitBaseManifest(serialized.encodeToByteArray(), validManifest) }
        store.commitBasePackFile(zhPart, zhEntry)
        check(!zhPart.exists() && store.basePackFile("base-zh").length() == zhEntry.bytes)
        store.commitBasePackFile(enPart, enEntry)
        rejected { store.commitBaseManifest(serialized.encodeToByteArray(), validManifest) }
        store.commitBasePackFile(assocPart, assocEntry)

        // Commit manifest atomically and verify round-trip
        store.commitBaseManifest(serialized.encodeToByteArray(), validManifest)
        check(store.installedBaseManifest() == validManifest)
        val fp1 = store.baseFingerprint()
        check(fp1.isNotEmpty())

        // Removing a pack invalidates installedBaseManifest()
        check(store.basePackFile("assoc-zh").delete())
        check(store.installedBaseManifest() == null)
    } finally {
        root.deleteRecursively()
    }

    // 3. Local HttpServer verifying manifest auth header, Range 206 resume, 200 overwrite,
    //    corrupt .part recovery, version short-circuit, and upgrade to v2
    val httpRoot = Files.createTempDirectory("ime-base-http-test").toFile()
    val serverToken = "test-compute-token-123"
    val packsMap = mutableMapOf(
        "base-zh.pack" to zhBytes,
        "base-en.pack" to enBytes,
        "assoc-zh.pack" to assocBytes
    )
    val manifestRef = AtomicReference(serialized)
    val manifestAuthSeen = AtomicReference("")
    val observedRangeHeader = AtomicReference("")
    val packHitCount = AtomicInteger(0)
    val forceFull200OnEn = AtomicInteger(1)

    val server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0)
    server.createContext("/api/compute/ime/packs/manifest") { ex ->
        manifestAuthSeen.set(ex.requestHeaders.getFirst("Authorization").orEmpty())
        if (ex.requestHeaders.getFirst("Authorization") != "Bearer $serverToken") {
            ex.sendResponseHeaders(401, -1)
            ex.close()
            return@createContext
        }
        val body = manifestRef.get().encodeToByteArray()
        ex.responseHeaders.add("Content-Type", "application/json")
        ex.sendResponseHeaders(200, body.size.toLong())
        ex.responseBody.use { it.write(body) }
    }
    server.createContext("/api/compute/ime/packs/") { ex ->
        packHitCount.incrementAndGet()
        if (ex.requestHeaders.getFirst("Authorization") != "Bearer $serverToken") {
            ex.sendResponseHeaders(401, -1)
            ex.close()
            return@createContext
        }
        val name = ex.requestURI.path.removePrefix("/api/compute/ime/packs/")
        val data = packsMap[name]
        if (data == null) {
            ex.sendResponseHeaders(404, -1)
            ex.close()
            return@createContext
        }
        val range = ex.requestHeaders.getFirst("Range")
        if (name == "base-zh.pack" && range != null) {
            observedRangeHeader.set(range)
        }
        val ignoreRangeForEn = name == "base-en.pack" && forceFull200OnEn.getAndSet(0) > 0
        if (!ignoreRangeForEn && range != null && range.startsWith("bytes=") && range.endsWith("-")) {
            val offset = range.removePrefix("bytes=").removeSuffix("-").toIntOrNull()
            if (offset != null && offset in 1 until data.size) {
                val slice = data.copyOfRange(offset, data.size)
                ex.responseHeaders.add("Content-Range", "bytes $offset-${data.size - 1}/${data.size}")
                ex.sendResponseHeaders(206, slice.size.toLong())
                ex.responseBody.use { it.write(slice) }
                return@createContext
            }
        }
        ex.sendResponseHeaders(200, data.size.toLong())
        ex.responseBody.use { it.write(data) }
    }
    server.start()
    try {
        val port = server.address.port
        val store = IMEPackStore(httpRoot) { from, to ->
            Files.move(File(from).toPath(), File(to).toPath(), StandardCopyOption.REPLACE_EXISTING)
        }
        store.baseDir.mkdirs()

        // Pre-seed valid partial base-zh.pack.part (64 KiB + 17 bytes) -> expect Range 206 resume
        val partialOffset = 64 * 1024 + 17
        store.basePackPartFile("base-zh").writeBytes(zhBytes.copyOfRange(0, partialOffset))

        // Pre-seed partial base-en.pack.part -> server responds 200 full body -> expect clean overwrite
        store.basePackPartFile("base-en").writeBytes(byteArrayOf(1, 2, 3, 4))

        // Pre-seed corrupt assoc-zh.pack.part of smaller size -> attempt 1 fails sha, attempt 2 re-downloads cleanly
        store.basePackPartFile("assoc-zh").writeBytes(ByteArray(128) { 0x5A })

        val fetched = BasePackHttpClient.fetchManifest(
            url = "http://127.0.0.1:$port/api/compute/ime/packs/manifest",
            bearerToken = serverToken
        )
        check(manifestAuthSeen.get() == "Bearer $serverToken")
        check(fetched.manifest == validManifest)

        val result1 = BasePackHttpClient.syncPacks(
            manifestResponse = fetched,
            store = store,
            packUrlFor = { entry -> "http://127.0.0.1:$port${entry.path}" },
            bearerToken = serverToken
        )
        check(result1 == BasePackSyncResult.UPDATED) { "Expected UPDATED, got $result1" }
        check(observedRangeHeader.get() == "bytes=$partialOffset-") {
            "Expected Range bytes=$partialOffset-, got '${observedRangeHeader.get()}'"
        }
        check(store.installedBaseManifest() == validManifest)
        check(store.verifyBasePackFile(store.basePackFile("base-zh"), zhEntry))
        check(store.verifyBasePackFile(store.basePackFile("base-en"), enEntry))
        check(store.verifyBasePackFile(store.basePackFile("assoc-zh"), assocEntry))
        check(!store.basePackPartFile("base-zh").exists())
        check(!store.basePackPartFile("base-en").exists())
        check(!store.basePackPartFile("assoc-zh").exists())

        // Same version -> zero HTTP pack traffic
        val hitsBefore = packHitCount.get()
        val result2 = BasePackHttpClient.syncPacks(
            manifestResponse = fetched,
            store = store,
            packUrlFor = { entry -> "http://127.0.0.1:$port${entry.path}" },
            bearerToken = serverToken
        )
        check(result2 == BasePackSyncResult.UP_TO_DATE)
        check(packHitCount.get() == hitsBefore) { "Expected zero pack hits on matching version" }

        // Upgrade version v2 with updated assoc-zh
        val assocV2Bytes = makeSyntheticBaseBytes("MPA1", 2 * 1024 + 99, 101)
        val assocV2Entry = assocEntry.copy(
            bytes = assocV2Bytes.size.toLong(),
            sha256 = IMEPackStore.sha256Hex(assocV2Bytes)
        )
        val v2Manifest = validManifest.copy(
            version = "v2-20261231-full-r2",
            packs = listOf(zhEntry, enEntry, assocV2Entry)
        )
        packsMap["assoc-zh.pack"] = assocV2Bytes
        manifestRef.set(IMEPackStore.serializeBasePackManifest(v2Manifest))

        val fetchedV2 = BasePackHttpClient.fetchManifest(
            url = "http://127.0.0.1:$port/api/compute/ime/packs/manifest",
            bearerToken = serverToken
        )
        val hitsBeforeV2 = packHitCount.get()
        val resultV2 = BasePackHttpClient.syncPacks(
            manifestResponse = fetchedV2,
            store = store,
            packUrlFor = { entry -> "http://127.0.0.1:$port${entry.path}" },
            bearerToken = serverToken
        )
        check(resultV2 == BasePackSyncResult.UPDATED)
        check(packHitCount.get() == hitsBeforeV2 + 1) { "Expected only changed assoc-zh to be downloaded" }
        check(store.installedBaseManifest() == v2Manifest)
        check(store.verifyBasePackFile(store.basePackFile("assoc-zh"), assocV2Entry))
    } finally {
        server.stop(0)
        httpRoot.deleteRecursively()
    }

    println("Base pack manifest, streaming verification & HTTP Range resume tests passed")
}

private fun testOovFirstSyllableRecall() {
    val packBytes = buildMpy1(
        personal = false,
        revision = 1L,
        inputWords = listOf(
            // zhong single chars (various frequencies including same log2 bucket tiebreaks)
            BuildWord("中", 1_566_787, listOf("zhong" to "z")),
            BuildWord("种", 85_874, listOf("zhong" to "z")),
            BuildWord("重", 54_918, listOf("zhong" to "z")),
            BuildWord("众", 17_195, listOf("zhong" to "z")),
            BuildWord("终", 5_838, listOf("zhong" to "z")),
            BuildWord("钟", 3_655, listOf("zhong" to "z")),
            BuildWord("仲", 773, listOf("zhong" to "z")),
            BuildWord("忠", 658, listOf("zhong" to "z")),
            BuildWord("衷", 625, listOf("zhong" to "z")),
            // Two-syllable prefix words that previously wiped out single chars
            BuildWord("终于", 90_000, listOf("zhongyu" to "zy")),
            BuildWord("忠于", 20_000, listOf("zhongyu" to "zy")),
            BuildWord("中雨", 10_000, listOf("zhongyu" to "zy")),
            // Remaining syllables for zhongyuge
            BuildWord("与", 1_381_939, listOf("yu" to "y")),
            BuildWord("于", 515_737, listOf("yu" to "y")),
            BuildWord("宇", 752, listOf("yu" to "y")),
            BuildWord("个", 677_928, listOf("ge" to "g")),
            BuildWord("哥", 41_413, listOf("ge" to "g")),
            // zhangsanfeng with shorter-syllable distractors ("zha", "zhan")
            BuildWord("扎", 50_000, listOf("zha" to "z")),
            BuildWord("战", 80_000, listOf("zhan" to "z")),
            BuildWord("张", 300_000, listOf("zhang" to "z")),
            BuildWord("章", 40_000, listOf("zhang" to "z")),
            BuildWord("掌", 20_000, listOf("zhang" to "z")),
            BuildWord("张三", 150_000, listOf("zhangsan" to "zs")),
            BuildWord("三", 600_000, listOf("san" to "s")),
            BuildWord("风", 300_000, listOf("feng" to "f")),
            BuildWord("峰", 100_000, listOf("feng" to "f")),
            // chenzixuan with shorter-syllable distractor ("che") and two-syllable prefix ("臣子"/"陈子")
            BuildWord("车", 400_000, listOf("che" to "c")),
            BuildWord("陈", 180_000, listOf("chen" to "c")),
            BuildWord("沉", 40_000, listOf("chen" to "c")),
            BuildWord("晨", 35_000, listOf("chen" to "c")),
            BuildWord("臣", 20_000, listOf("chen" to "c")),
            BuildWord("臣子", 50_000, listOf("chenzi" to "cz")),
            BuildWord("陈子", 25_000, listOf("chenzi" to "cz")),
            BuildWord("子", 400_000, listOf("zi" to "z")),
            BuildWord("选", 200_000, listOf("xuan" to "x")),
            // liujiahao with shorter-syllable distractor ("li") and two-syllable prefix ("六家")
            BuildWord("里", 700_000, listOf("li" to "l")),
            BuildWord("刘", 150_000, listOf("liu" to "l")),
            BuildWord("六", 200_000, listOf("liu" to "l")),
            BuildWord("流", 100_000, listOf("liu" to "l")),
            BuildWord("六家", 30_000, listOf("liujia" to "lj")),
            BuildWord("家", 500_000, listOf("jia" to "j")),
            BuildWord("好", 900_000, listOf("hao" to "h")),
            // xian -> xiana syllable-boundary shift test
            BuildWord("下", 500_000, listOf("xia" to "x")),
            BuildWord("夏", 100_000, listOf("xia" to "x")),
            BuildWord("先", 400_000, listOf("xian" to "x")),
            BuildWord("现", 300_000, listOf("xian" to "x")),
            BuildWord("那", 600_000, listOf("na" to "n"))
        )
    )
    val pack = PinyinPack(ByteBuffer.wrap(packBytes), personal = false)

    // 1. Fresh decode: zhongyuge preserves bestPath, longest prefix words, AND full first-syllable single-char list
    val fresh = PinyinDecoder(pack, null)
    val zRes = fresh.decode("zhongyuge", 1, limit = 64)
    val zTexts = zRes.map { it.text }
    check(zTexts.first() == "终于个") { "Expected bestPath 终于个 first, got $zTexts" }
    val idxPrefix = zTexts.indexOf("终于")
    val idxZhong = zTexts.indexOf("中")
    val idxZhong2 = zTexts.indexOf("钟")
    val idxZhong3 = zTexts.indexOf("仲")
    val idxZhong4 = zTexts.indexOf("忠")
    val idxZhong5 = zTexts.indexOf("衷")
    check(idxPrefix in 1 until idxZhong) { "Expected longest prefix 终于 before single chars, got $zTexts" }
    check(zRes[idxPrefix].consumed == 7) { "Expected consumed=7 for 终于, got ${zRes[idxPrefix]}" }
    for (ch in listOf("中", "种", "重", "众", "终", "钟", "仲", "忠", "衷")) {
        val hit = zRes.firstOrNull { it.text == ch && it.consumed == 5 }
        check(hit != null) { "Missing first-syllable char $ch(5) in $zRes" }
    }
    // Same log2(freq) bucket tiebreak must respect freq order (仲 773 > 忠 658 > 衷 625)
    check(idxZhong3 < idxZhong4 && idxZhong4 < idxZhong5) {
        "Expected freq order 仲 < 忠 < 衷, got $zTexts"
    }
    check(idxZhong2 > idxZhong) { "Expected 中 before 钟, got $zTexts" }

    // 2. Incremental prefix DP cache keystroke-by-keystroke typing must never drop first-syllable chars
    val inc = PinyinDecoder(pack, null)
    var gen = 1L
    var last = emptyList<Candidate>()
    for (prefixLen in 1.."zhongyuge".length) {
        last = inc.decode("zhongyuge".substring(0, prefixLen), gen++, limit = 64)
    }
    for (ch in listOf("终于", "忠于", "中雨", "中", "种", "重", "众", "终", "钟", "仲", "忠", "衷")) {
        check(last.any { it.text == ch }) { "Incremental zhongyuge missing $ch: $last" }
    }
    check(last.first { it.text == "钟" }.consumed == 5)

    // 3. Apostrophe & broken tail fallback
    val aposRes = PinyinDecoder(pack, null).decode("zhong'yu'ge", 1, limit = 64)
    check(aposRes.any { it.text == "钟" && it.consumed == 6 }) { "Expected 钟(6) for zhong'yu'ge, got $aposRes" }
    val brokenRes = PinyinDecoder(pack, null).decode("zhongyqqq", 1, limit = 64)
    check(brokenRes.any { it.text == "钟" && it.consumed == 5 }) { "Expected 钟(5) for broken zhongyqqq, got $brokenRes" }

    // 4. Multi-syllable OOV names with shorter-syllable distractors select TRUE first syllable
    val zhangRes = PinyinDecoder(pack, null).decode("zhangsanfeng", 1, limit = 64)
    check(zhangRes.any { it.text == "张三" && it.consumed == 8 }) { "Missing 张三 prefix: $zhangRes" }
    check(zhangRes.any { it.text == "张" && it.consumed == 5 }) { "Missing 张(5): $zhangRes" }
    check(zhangRes.any { it.text == "章" && it.consumed == 5 }) { "Missing 章(5): $zhangRes" }
    check(zhangRes.none { it.text == "扎" || it.text == "战" }) { "Should not leak shorter-syllable distractors: $zhangRes" }

    val chenRes = PinyinDecoder(pack, null).decode("chenzixuan", 1, limit = 64)
    check(chenRes.any { it.text == "臣子" && it.consumed == 6 }) { "Missing 臣子 prefix: $chenRes" }
    check(chenRes.any { it.text == "陈子" && it.consumed == 6 }) { "Missing 陈子 prefix: $chenRes" }
    check(chenRes.any { it.text == "陈" && it.consumed == 4 }) { "Missing 陈(4): $chenRes" }
    check(chenRes.any { it.text == "晨" && it.consumed == 4 }) { "Missing 晨(4): $chenRes" }
    check(chenRes.none { it.text == "车" }) { "Should not leak shorter-syllable distractor 车: $chenRes" }

    val liuRes = PinyinDecoder(pack, null).decode("liujiahao", 1, limit = 64)
    check(liuRes.any { it.text == "六家" && it.consumed == 6 }) { "Missing 六家 prefix: $liuRes" }
    check(liuRes.any { it.text == "刘" && it.consumed == 3 }) { "Missing 刘(3): $liuRes" }
    check(liuRes.none { it.text == "里" }) { "Should not leak shorter-syllable distractor 里: $liuRes" }

    // 5. Syllable boundary shift on incremental extend: xian -> xiana ("xia na")
    val shiftDec = PinyinDecoder(pack, null)
    val xianRes = shiftDec.decode("xian", 1, limit = 64)
    check(xianRes.any { it.text == "先" && it.consumed == 4 }) { "Missing 先(4) for xian: $xianRes" }
    val xianaRes = shiftDec.decode("xiana", 2, limit = 64)
    check(xianaRes.any { it.text == "下" && it.consumed == 3 }) { "Missing 下(3) after syllable shift xian->xiana: $xianaRes" }
    check(xianaRes.any { it.text == "夏" && it.consumed == 3 }) { "Missing 夏(3) after syllable shift xian->xiana: $xianaRes" }

    println("OOV first-syllable recall tests passed")
}

private fun testPolishStyleContract() {
    // 1. Canonical wire contract aligned with Go backend u149 & iOS u151
    val validWireValues = listOf("", "concise", "structured", "rich")
    val expectedNormalized = mapOf(
        "" to "",
        "concise" to "concise",
        "structured" to "structured",
        "rich" to "rich",
        "unknown" to "",
        "CONCISE" to ""
    )
    fun normalizePolishStyle(style: String): String =
        if (style in validWireValues) style else ""
    fun buildPolishPayload(text: String, style: String): Map<String, String> = linkedMapOf(
        "text" to text,
        "scene" to "auto",
        "appName" to "com.example.chat",
        "deviceName" to "Pixel"
    ).apply {
        val norm = normalizePolishStyle(style)
        if (norm.isNotEmpty()) put("polishStyle", norm)
    }

    for ((input, expected) in expectedNormalized) {
        check(normalizePolishStyle(input) == expected) { "normalize($input) != $expected" }
        val payload = buildPolishPayload("测试文本", input)
        if (expected.isEmpty()) {
            check("polishStyle" !in payload) { "Default/unknown polishStyle must be omitted for backward compatibility: $payload" }
        } else {
            check(payload["polishStyle"] == expected) { "Expected polishStyle=$expected, got $payload" }
        }
    }

    // 2. Verify IMECompute.kt, TopStrip.kt, and MypelessIME.kt wire contract parity when run from repo root
    val imeComputeFile = File("internal/mobileapp/android/IMECompute.kt")
    val topStripFile = File("internal/mobileapp/android/TopStrip.kt")
    val imeFile = File("internal/mobileapp/android/MypelessIME.kt")
    if (imeComputeFile.exists() && topStripFile.exists() && imeFile.exists()) {
        val computeSrc = imeComputeFile.readText()
        check("const val NATURAL = \"\"" in computeSrc)
        check("const val CONCISE = \"concise\"" in computeSrc)
        check("const val STRUCTURED = \"structured\"" in computeSrc)
        check("const val RICH = \"rich\"" in computeSrc)
        check("payload.put(\"polishStyle\", normalized)" in computeSrc)
        check("polishStyle: String = \"\"" in computeSrc)

        val stripSrc = topStripFile.readText()
        check("var onPolishWithStyle:" in stripSrc)
        check("var onRepolishWithStyle:" in stripSrc)
        check("setOnLongClickListener" in stripSrc)
        check("if (embeddedMode) return@setOnLongClickListener false" in stripSrc)
        check("Slot.POLISH_PICKER" in stripSrc)
        check("Slot.TEXT_POLISHING -> textPolishingBar" in stripSrc)
        check("Slot.REVERT_BAR -> revertActionBar" in stripSrc)
        check("PolishStyle.STRUCTURED) 1.28f else 1f" in stripSrc)
        for ((style, label) in mapOf("CONCISE" to "精简", "STRUCTURED" to "结构化", "RICH" to "丰富")) {
            check("PolishStyle.$style -> \"$label\"" in stripSrc)
        }
        check("revertStyle: String = \"\"" in stripSrc)
        for (lbl in listOf("\"自然\"", "\"精简\"", "\"结构化\"", "\"丰富\"", "\"原稿\"")) {
            check(lbl in stripSrc) { "TopStrip.kt missing label $lbl" }
        }

        val imeSrc = imeFile.readText()
        check("internal fun triggerPolish(style: String = PolishStyle.NATURAL)" in imeSrc)
        check("internal fun repolishFromRevert(style: String)" in imeSrc)
        check("route.polishStream(inputText, app, phone, cancelHandle, onStreamEvent, normalizedStyle)" in imeSrc)
    }

    // Keep the style prompt visible until the first streamed chunk.
    val inline = VoicePopQueue()
    inline.startDirectPolish("")
    check(inline.targetText.isEmpty() && !inline.canSkipPolish)
    inline.onStreamEvent(VoiceStreamEvent.Delta("精简"))
    inline.onStreamEvent(VoiceStreamEvent.Delta("结果"))
    check(inline.targetText == "精简结果")
    inline.reset()
    check(inline.targetText.isEmpty() && !inline.hasPending)

    // 3. Re-polish safety guard via VoiceRevertPolicy (never overwrite user-edited text or wrong connection)
    val offer = VoiceRevertPolicy.create(
        finalText = "今天天气很好，我们去散步。",
        rawText = "今天天气很好我们去散步",
        aiModel = "GPT-6",
        polished = true,
        nowMs = 1_000L,
        connectionToken = 42
    )!!
    check(
        VoiceRevertPolicy.canRevert(
            offer = offer,
            nowMs = 2_500L,
            currentConnectionToken = 42,
            selectedText = "",
            textBeforeCursor = "前缀：今天天气很好，我们去散步。"
        )
    )
    check(
        !VoiceRevertPolicy.canRevert(
            offer = offer,
            nowMs = 2_500L,
            currentConnectionToken = 42,
            selectedText = "",
            textBeforeCursor = "用户手动修改后的内容"
        )
    )
    check(
        !VoiceRevertPolicy.canRevert(
            offer = offer,
            nowMs = 2_500L,
            currentConnectionToken = 99,
            selectedText = "",
            textBeforeCursor = "今天天气很好，我们去散步。"
        )
    )
    check(
        !VoiceRevertPolicy.canRevert(
            offer = offer,
            nowMs = 2_500L,
            currentConnectionToken = 42,
            selectedText = "散步",
            textBeforeCursor = "今天天气很好，我们去散步。"
        )
    )
    check(
        !VoiceRevertPolicy.canRevert(
            offer = offer,
            nowMs = 1_000L + VoiceRevertPolicy.TTL_MS,
            currentConnectionToken = 42,
            selectedText = "",
            textBeforeCursor = "今天天气很好，我们去散步。"
        )
    )

    println("PolishStyle contract tests passed")
}

private data class BuildLMUnigram(val text: String, val prob: Double, val bo: Double = 0.0)
private data class BuildLMBigram(val w1: Int, val w2: Int, val prob: Double, val bo: Double = 0.0)
private data class BuildLMTrigram(val w1: Int, val w2: Int, val w3: Int, val prob: Double)

private fun quantizeLMProb(v: Double): Short {
    val scaled = kotlin.math.round(v * 3000.0)
    return when {
        scaled < -32767.0 -> (-32767).toShort()
        scaled > 0.0 -> 0.toShort()
        else -> scaled.toInt().toShort()
    }
}

private fun align4(n: Int): Int = (n + 3) and 3.inv()

private fun ByteArray.rehashMlm1(): ByteArray {
    fill(0, 64, 96)
    MessageDigest.getInstance("SHA-256").digest(this).copyInto(this, 64)
    return this
}

private fun buildMlm1(
    unigrams: List<BuildLMUnigram>,
    bigrams: List<BuildLMBigram> = emptyList(),
    trigrams: List<BuildLMTrigram> = emptyList(),
    unkProb: Double = 0.0
): ByteArray {
    data class UniRec(val orig: Int, val text: String, val probQ: Short, val boQ: Short)
    val sortedUni = unigrams.mapIndexed { idx, u ->
        UniRec(idx, u.text, quantizeLMProb(u.prob), quantizeLMProb(u.bo))
    }.sortedWith { a, b -> compareUTF8(a.text, b.text) }
    val remap = IntArray(unigrams.size)
    val pool = ByteArrayOutputStream()
    val textMeta = ArrayList<Pair<Int, Int>>(sortedUni.size)
    var minProbQ = Short.MAX_VALUE
    sortedUni.forEachIndexed { newIdx, u ->
        remap[u.orig] = newIdx
        if (u.probQ < minProbQ) minProbQ = u.probQ
        val b = u.text.encodeToByteArray()
        textMeta.add(pool.size() to b.size)
        pool.write(b)
    }
    while (pool.size() % 4 != 0) pool.write(0)
    val unkProbQ = if (unkProb < 0.0) quantizeLMProb(unkProb) else minProbQ

    data class BgRec(val w1: Int, val w2: Int, val probQ: Short, val boQ: Short)
    val sortedBg = bigrams.map { bg ->
        BgRec(remap[bg.w1], remap[bg.w2], quantizeLMProb(bg.prob), quantizeLMProb(bg.bo))
    }.sortedWith(compareBy<BgRec> { it.w1 }.thenBy { it.w2 })
    val bgStarts = IntArray(sortedUni.size + 1)
    var bgCur = 0
    for (w1 in sortedUni.indices) {
        bgStarts[w1] = bgCur
        while (bgCur < sortedBg.size && sortedBg[bgCur].w1 == w1) bgCur++
    }
    bgStarts[sortedUni.size] = sortedBg.size

    fun findBg(w1: Int, w2: Int): Int {
        val lo = bgStarts[w1]
        val hi = bgStarts[w1 + 1]
        for (i in lo until hi) {
            if (sortedBg[i].w2 == w2) return i
        }
        error("orphan trigram ($w1, $w2)")
    }

    data class TgRec(val bgIdx: Int, val w3: Int, val probQ: Short)
    val sortedTg = trigrams.map { tg ->
        TgRec(findBg(remap[tg.w1], remap[tg.w2]), remap[tg.w3], quantizeLMProb(tg.prob))
    }.sortedWith(compareBy<TgRec> { it.bgIdx }.thenBy { it.w3 })

    val tpBgIdx = ArrayList<Int>()
    val tpTgStart = ArrayList<Int>()
    val tpBoQ = ArrayList<Short>()
    var tgCur = 0
    for (bIdx in sortedBg.indices) {
        val hasTg = tgCur < sortedTg.size && sortedTg[tgCur].bgIdx == bIdx
        if (sortedBg[bIdx].boQ == 0.toShort() && !hasTg) continue
        tpBgIdx.add(bIdx)
        tpTgStart.add(tgCur)
        tpBoQ.add(sortedBg[bIdx].boQ)
        while (tgCur < sortedTg.size && sortedTg[tgCur].bgIdx == bIdx) tgCur++
    }
    tpTgStart.add(sortedTg.size)

    val vCount = sortedUni.size
    val bCount = sortedBg.size
    val pCount = tpBgIdx.size
    val tCount = sortedTg.size
    val poolBytes = pool.size()
    val totalSize = 96 +
        (vCount + 1) * 16 +
        poolBytes +
        bCount * 4 +
        align4(bCount * 2) +
        pCount * 4 +
        (pCount + 1) * 4 +
        align4(pCount * 2) +
        tCount * 4 +
        align4(tCount * 2)

    val buf = ByteBuffer.allocate(totalSize).order(ByteOrder.LITTLE_ENDIAN)
    buf.put("MLM1".encodeToByteArray())
    buf.putShort(1)
    buf.putShort(0)
    buf.putInt(totalSize)
    buf.putInt(vCount)
    buf.putInt(bCount)
    buf.putInt(pCount)
    buf.putInt(tCount)
    buf.putInt(poolBytes)
    buf.putShort(3000)
    buf.putShort(unkProbQ)
    buf.position(96)

    for (i in 0 until vCount) {
        val (off, len) = textMeta[i]
        buf.putInt(off).putShort(len.toShort()).putShort(0)
            .putShort(sortedUni[i].probQ).putShort(sortedUni[i].boQ).putInt(bgStarts[i])
    }
    buf.putInt(0).putShort(0).putShort(0).putShort(0).putShort(0).putInt(bCount)
    buf.put(pool.toByteArray())
    for (bg in sortedBg) buf.putInt(bg.w2)
    for (bg in sortedBg) buf.putShort(bg.probQ)
    if (bCount and 1 == 1) buf.putShort(0)
    for (idx in tpBgIdx) buf.putInt(idx)
    for (st in tpTgStart) buf.putInt(st)
    for (bo in tpBoQ) buf.putShort(bo)
    if (pCount and 1 == 1) buf.putShort(0)
    for (tg in sortedTg) buf.putInt(tg.w3)
    for (tg in sortedTg) buf.putShort(tg.probQ)
    if (tCount and 1 == 1) buf.putShort(0)
    check(buf.position() == totalSize)
    return buf.array().rehashMlm1()
}

private fun testLanguageModelPackAndViterbi() {
    // 1. Exact golden vectors matching Go internal/imepack/lm_test.go TestMLM1GoldenRoundTripAndFormulas
    val raw = buildMlm1(
        unkProb = -6.272,
        unigrams = listOf(
            BuildLMUnigram("真好", -3.2, -0.1), // orig 0
            BuildLMUnigram("今天", -2.0, -0.4), // orig 1
            BuildLMUnigram("天气", -2.5, -0.3), // orig 2
            BuildLMUnigram("真号", -4.0, 0.0),  // orig 3
            BuildLMUnigram("下雨", -3.5, -0.2)  // orig 4
        ),
        bigrams = listOf(
            BuildLMBigram(1, 2, -1.0, -0.5),
            BuildLMBigram(2, 0, -1.5, 0.0),
            BuildLMBigram(2, 3, -3.8, -0.1),
            BuildLMBigram(1, 4, -2.5, -0.25)
        ),
        trigrams = listOf(
            BuildLMTrigram(1, 2, 0, -0.3)
        )
    )

    val tmpFile = Files.createTempFile("lm-golden", ".pack").toFile()
    try {
        tmpFile.writeBytes(raw)
        val lm = LanguageModelPack.open(tmpFile)
        check(lm.unigramCount == 5 && lm.bigramCount == 4 && lm.tgParentCount == 3 && lm.trigramCount == 1)
        check(lm.probScale == 3000.toShort() && lm.unkProbQ == (-18816).toShort())

        val wToday = lm.wordID("今天")
        val wWeather = lm.wordID("天气")
        val wGood = lm.wordID("真好")
        val wBad = lm.wordID("真号")
        val wRain = lm.wordID("下雨")
        check(wToday >= 0 && lm.wordText(wToday) == "今天")
        check(wWeather >= 0 && wGood >= 0 && wBad >= 0 && wRain >= 0)
        check(lm.wordID("不存在") == -1 && lm.wordID("") == -1)

        // Direct bigram hit & transition boost
        check(lm.score2Q(wToday, wWeather) == -3000)
        check(lm.transitionBoost(wToday, wWeather) == 448)
        // Exact midpoint
        check(lm.score2Q(wToday, wRain) == -7500)
        check(lm.transitionBoost(wToday, wRain) == 280)
        // Katz/KN bigram backoff
        check(lm.score2Q(wToday, wGood) == -10800)
        check(lm.transitionBoost(wToday, wGood) == 156)
        // Trigram direct hit
        check(lm.score3Q(wToday, wWeather, wGood) == -900)
        check(lm.trigramDelta(wToday, wWeather, wGood) == 254)
        // Trigram backoff with non-zero tpBoQ
        check(lm.score3Q(wToday, wWeather, wBad) == -12900)
        check(lm.trigramDelta(wToday, wWeather, wBad) == -106)
        // Mathematical floor division for negative non-exact diff (-300 * 212 / 3000 = -21.2 -> -22)
        check(lm.trigramDelta(wWeather, wBad, wToday) == -22)
        // Zero-bo parent (not in tpBgIdx)
        check(lm.score3Q(wWeather, wGood, wToday) == lm.score2Q(wGood, wToday))
        check(lm.trigramDelta(wWeather, wGood, wToday) == 0)
        // Missing bigram backoff
        check(lm.score3Q(wGood, wWeather, wRain) == lm.score2Q(wWeather, wRain))
        check(lm.trigramDelta(wGood, wWeather, wRain) == 0)
        // OOV safety
        check(lm.transitionBoost(-1, wToday) == 0)
        check(lm.transitionBoost(99999, wToday) == 0)
        check(lm.trigramDelta(-1, wToday, wWeather) == 0)

        // O(1) open skips SHA-256 while verifySha=true rejects bit flip in SHA header
        val badSha = raw.clone()
        badSha[64] = (badSha[64].toInt() xor 1).toByte()
        LanguageModelPack(ByteBuffer.wrap(badSha), verifySha = false)
        rejected { LanguageModelPack(ByteBuffer.wrap(badSha), verifySha = true) }

        // Header & alignment corruption rejection
        rejected { LanguageModelPack(ByteBuffer.wrap(raw.copyOf(64))) }
        val badMagic = raw.clone().also { it[0] = 'X'.code.toByte() }.rehashMlm1()
        rejected { LanguageModelPack(ByteBuffer.wrap(badMagic)) }
        val badPad = buildMlm1(
            unigrams = listOf(BuildLMUnigram("a", -1.0), BuildLMUnigram("bb", -1.5)),
            bigrams = listOf(BuildLMBigram(0, 1, -0.5, -0.2)),
            trigrams = listOf(BuildLMTrigram(0, 1, 0, -0.1))
        )
        LanguageModelPack(ByteBuffer.wrap(badPad), verifySha = true)
        val corruptedPad = badPad.clone()
        // bgProbQ pad byte for V=2, poolBytes=4, B=1 is at 96 + 3*16 + 4 + 4 + 2 = 154
        corruptedPad[154] = 0x55
        rejected { LanguageModelPack(ByteBuffer.wrap(corruptedPad.rehashMlm1())) }

        // Clamping bounds ([0, 560] and [-256, 384])
        val clampLm = LanguageModelPack(
            ByteBuffer.wrap(
                buildMlm1(
                    unigrams = listOf(
                        BuildLMUnigram("a", -6.0, -2.0),
                        BuildLMUnigram("b", -6.0, -2.0),
                        BuildLMUnigram("c", -6.0, -2.0)
                    ),
                    bigrams = listOf(
                        BuildLMBigram(0, 1, 0.0, -4.0),
                        BuildLMBigram(1, 2, -6.0, -0.01)
                    ),
                    trigrams = listOf(BuildLMTrigram(0, 1, 2, 0.0))
                )
            ),
            verifySha = true
        )
        check(clampLm.transitionBoost(0, 1) == 560)
        check(clampLm.transitionBoost(1, 2) == 0)
        check(clampLm.trigramDelta(0, 1, 2) == 384)
        check(clampLm.trigramDelta(0, 1, 0) == -256)

        // 2. Viterbi 2-gram + inline 3-gram disambiguation
        val basePack = PinyinPack(
            ByteBuffer.wrap(
                buildMpy1(
                    personal = false,
                    revision = 1,
                    inputWords = listOf(
                        BuildWord("今天", 50_000, listOf("jintian" to "jt")),
                        BuildWord("天气", 50_000, listOf("tianqi" to "tq")),
                        BuildWord("真好", 40_000, listOf("zhenhao" to "zh")),
                        BuildWord("真号", 80_000, listOf("zhenhao" to "zh"))
                    )
                )
            ),
            personal = false
        )
        val withoutLm = PinyinDecoder(basePack, null).decode("jintiantianqizhenhao", 1L).first().text
        check(withoutLm == "今天天气真号") { "Without LM expected higher-unigram 真号, got $withoutLm" }
        val withLm = PinyinDecoder(basePack, null, lm = lm).decode("jintiantianqizhenhao", 1L).first().text
        check(withLm == "今天天气真好") { "With LM expected trigram winner 今天天气真好, got $withLm" }

        // 3. Beam top-2 history preservation per `last` (prev2 context survives convergence on middle word)
        val beamBase = PinyinPack(
            ByteBuffer.wrap(
                buildMpy1(
                    personal = false,
                    revision = 1,
                    inputWords = listOf(
                        BuildWord("甲", 200_000, listOf("jia" to "j")),
                        BuildWord("假", 70_000, listOf("jia" to "j")),
                        BuildWord("中", 50_000, listOf("zhong" to "z")),
                        BuildWord("尾", 50_000, listOf("wei" to "w"))
                    )
                )
            ),
            personal = false
        )
        val beamLm = LanguageModelPack(
            ByteBuffer.wrap(
                buildMlm1(
                    unigrams = listOf(
                        BuildLMUnigram("甲", -2.0, -0.2),
                        BuildLMUnigram("假", -2.0, -0.2),
                        BuildLMUnigram("中", -2.0, -0.2),
                        BuildLMUnigram("尾", -5.5, 0.0)
                    ),
                    bigrams = listOf(
                        BuildLMBigram(0, 2, -1.0, -3.5), // 甲 -> 中 (strong negative trigram backoff)
                        BuildLMBigram(1, 2, -1.0, -0.1), // 假 -> 中 (has strong trigram to 尾)
                        BuildLMBigram(2, 3, -5.0, 0.0)   // 中 -> 尾 (weak 2-gram)
                    ),
                    trigrams = listOf(
                        BuildLMTrigram(1, 2, 3, -0.1)    // 假 中 尾 (+384 delta!)
                    )
                )
            ),
            verifySha = true
        )
        val beamNoLm = PinyinDecoder(beamBase, null).decode("jiazhongwei", 1L).first().text
        check(beamNoLm == "甲中尾") { "Without LM expected 甲中尾, got $beamNoLm" }
        val beamWithLm = PinyinDecoder(beamBase, null, lm = beamLm).decode("jiazhongwei", 1L).first().text
        check(beamWithLm == "假中尾") { "Top-2 history per last should allow trigram 假中尾 to win, got $beamWithLm" }
    } finally {
        tmpFile.delete()
    }

    println("LanguageModelPack MLM1 & Viterbi 2/3-gram tests passed")
}

private fun testOptionalPacksAndUserDomainsAndStatus() {
    val tempRoot = Files.createTempDirectory("ime-opt-domains-test").toFile()
    try {
        val store = IMEPackStore(tempRoot) { src, dst ->
            Files.move(File(src).toPath(), File(dst).toPath(), StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING)
        }
        val zhBytes = buildMpy1(false, 1, listOf(BuildWord("你好", 1000, listOf("nihao" to "nh")), BuildWord("世界", 900, listOf("shijie" to "sj"))))
        val enBytes = buildMpy1(false, 1, listOf(BuildWord("hello", 1000, listOf("hello" to "hello"))))
        val assocBytes = ByteBuffer.allocate(64).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("MPA1".encodeToByteArray()).putShort(1).putShort(0).putInt(64).putInt(0).putInt(0).putInt(0)
        }.array().rehashMpa1()
        val lmBytes = buildMlm1(
            unigrams = listOf(BuildLMUnigram("你好", -2.0, -0.2), BuildLMUnigram("世界", -2.2, 0.0)),
            bigrams = listOf(BuildLMBigram(0, 1, -0.5, 0.0))
        )

        // 1. O(1) MPY1 word count header reader
        check(IMEPackStore.readMpy1WordCount(zhBytes.copyOf(32)) == 2)
        val tmpMpy = File(tempRoot, "wordcount.pack").apply { writeBytes(zhBytes) }
        check(IMEPackStore.readMpy1WordCount(tmpMpy) == 2)
        check(IMEPackStore.readMpy1WordCount(ByteArray(16)) == null)
        check(IMEPackStore.readMpy1WordCount(lmBytes.copyOf(32)) == null)
        tmpMpy.delete()

        // 2. SyncMeta persistence round-trip
        check(store.readSyncMeta() == DictSyncMeta(0L, "seed", ""))
        val meta = DictSyncMeta(lastSyncAt = 1735689600000L, lastSyncSource = "lan", lastError = "")
        store.writeSyncMeta(meta)
        check(store.readSyncMeta() == meta)
        check(IMEPackStore.parseSyncMeta("{\"lastSyncAt\":10,\"lastSyncSource\":\"bogus\",\"lastError\":\"bad\"}") == DictSyncMeta(10L, "seed", ""))

        // 3. Backward-compat optional_packs parsing & strict packs.size == 3
        val coreEntries = listOf(
            BasePackEntry("base-zh", "base-zh.pack", "mpy1", zhBytes.size.toLong(), IMEPackStore.sha256Hex(zhBytes), "/api/compute/ime/packs/base-zh.pack"),
            BasePackEntry("base-en", "base-en.pack", "mpy1", enBytes.size.toLong(), IMEPackStore.sha256Hex(enBytes), "/api/compute/ime/packs/base-en.pack"),
            BasePackEntry("assoc-zh", "assoc-zh.pack", "mpa1", assocBytes.size.toLong(), IMEPackStore.sha256Hex(assocBytes), "/api/compute/ime/packs/assoc-zh.pack")
        )
        val lmEntry = BasePackEntry("lm-zh", "lm-zh.pack", "mlm1", lmBytes.size.toLong(), IMEPackStore.sha256Hex(lmBytes), "/api/compute/ime/packs/lm-zh.pack")
        val legacyManifest = BasePackManifest(1, "v2-legacy", "full", coreEntries)
        val legacyParsed = IMEPackStore.parseBasePackManifest(IMEPackStore.serializeBasePackManifest(legacyManifest))
        check(legacyParsed.optionalPacks.isEmpty())

        val fullManifest = BasePackManifest(1, "v2-withlm", "full", coreEntries, listOf(lmEntry))
        val fullJson = IMEPackStore.serializeBasePackManifest(fullManifest)
        val fullParsed = IMEPackStore.parseBasePackManifest(fullJson)
        check(fullParsed.packs.size == 3 && fullParsed.optionalPacks == listOf(lmEntry))
        // Adding lm-zh inside packs[] MUST still be rejected!
        rejected { IMEPackStore.validateBasePackManifest(BasePackManifest(1, "v2-bad", "full", coreEntries + lmEntry)) }

        // 4. Core 3 packs STILL commit when lm-zh returns 404; subsequent sync installs lm-zh without re-fetching core 3
        val coreHits = AtomicInteger(0)
        val lmServeEnabled = java.util.concurrent.atomic.AtomicBoolean(false)
        val server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0)
        val userDomainA = buildMpy1(false, 1, listOf(BuildWord("心肌梗死", 5000, listOf("xinjigengsi" to "xjgs"))))
        val userDomainB = buildMpy1(false, 1, listOf(BuildWord("不可抗力", 5000, listOf("bukekangli" to "bkkl"))))
        val userDomainManifestRef = AtomicReference(
            IMEPackStore.serializeUserDomainManifest(
                UserDomainManifest(
                    schema = 1,
                    revision = "u-rev1",
                    packs = listOf(
                        UserDomainEntry("user-med", "user-med.pack", userDomainA.size.toLong(), IMEPackStore.sha256Hex(userDomainA), "/api/compute/ime/domains/user-med.pack"),
                        UserDomainEntry("user-legal", "user-legal.pack", userDomainB.size.toLong(), IMEPackStore.sha256Hex(userDomainB), "/api/compute/ime/domains/user-legal.pack")
                    )
                )
            )
        )
        try {
            server.createContext("/api/compute/ime/packs/manifest") { ex ->
                val body = fullJson.encodeToByteArray()
                ex.sendResponseHeaders(200, body.size.toLong())
                ex.responseBody.use { it.write(body) }
            }
            fun registerPack(path: String, bytes: ByteArray, isCore: Boolean) {
                server.createContext(path) { ex ->
                    if (isCore) coreHits.incrementAndGet()
                    if (!isCore && !lmServeEnabled.get()) {
                        ex.sendResponseHeaders(404, -1)
                        ex.close()
                        return@createContext
                    }
                    ex.sendResponseHeaders(200, bytes.size.toLong())
                    ex.responseBody.use { it.write(bytes) }
                }
            }
            registerPack("/api/compute/ime/packs/base-zh.pack", zhBytes, true)
            registerPack("/api/compute/ime/packs/base-en.pack", enBytes, true)
            registerPack("/api/compute/ime/packs/assoc-zh.pack", assocBytes, true)
            registerPack("/api/compute/ime/packs/lm-zh.pack", lmBytes, false)
            server.createContext("/api/compute/ime/domains/manifest") { ex ->
                check(ex.requestHeaders.getFirst("Authorization") == "Bearer test-token")
                val body = userDomainManifestRef.get().encodeToByteArray()
                ex.sendResponseHeaders(200, body.size.toLong())
                ex.responseBody.use { it.write(body) }
            }
            server.createContext("/api/compute/ime/domains/user-med.pack") { ex ->
                check(ex.requestHeaders.getFirst("Authorization") == "Bearer test-token")
                ex.sendResponseHeaders(200, userDomainA.size.toLong())
                ex.responseBody.use { it.write(userDomainA) }
            }
            server.createContext("/api/compute/ime/domains/user-legal.pack") { ex ->
                check(ex.requestHeaders.getFirst("Authorization") == "Bearer test-token")
                ex.sendResponseHeaders(200, userDomainB.size.toLong())
                ex.responseBody.use { it.write(userDomainB) }
            }
            server.start()
            val baseUrl = "http://127.0.0.1:${server.address.port}"

            // First sync: lm-zh is 404, core 3 packs MUST still commit!
            val resp1 = BasePackHttpClient.fetchManifest("$baseUrl/api/compute/ime/packs/manifest")
            val outcome1 = BasePackHttpClient.syncPacksDetailed(resp1, store, { "$baseUrl${it.path}" })
            check(outcome1.result == BasePackSyncResult.UPDATED && outcome1.coreUpdated && !outcome1.optionalUpdated && outcome1.optionalFailed)
            check(store.installedBaseManifest()?.version == "v2-withlm")
            check(!store.isLmInstalled())
            check(coreHits.get() == 3)

            // Second sync: lm-zh now available -> core 3 NOT re-downloaded, lm-zh installs!
            lmServeEnabled.set(true)
            val outcome2 = BasePackHttpClient.syncPacksDetailed(resp1, store, { "$baseUrl${it.path}" })
            check(outcome2.result == BasePackSyncResult.UPDATED && !outcome2.coreUpdated && outcome2.optionalUpdated && !outcome2.optionalFailed)
            check(coreHits.get() == 3) { "Core packs should not re-download, got ${coreHits.get()}" }
            check(store.isLmInstalled())
            check(store.installedLmVersion().startsWith("lm-"))

            // Third sync: everything up-to-date!
            val outcome3 = BasePackHttpClient.syncPacksDetailed(resp1, store, { "$baseUrl${it.path}" })
            check(outcome3.result == BasePackSyncResult.UP_TO_DATE)

            // 5. User domains priority (user-* FIRST + recommended up to 4) & pruning
            val source = "0123456789abcdef0123456789abcdef"
            store.apply("select", source, 1uL)
            val rec1Bytes = buildMpy1(false, 1, listOf(BuildWord("光刻胶", 4000, listOf("guangkejiao" to "gkj"))))
            val rec2Bytes = buildMpy1(false, 1, listOf(BuildWord("大模型", 4000, listOf("damoxing" to "dmx"))))
            val rec3Bytes = buildMpy1(false, 1, listOf(BuildWord("向量库", 4000, listOf("xiangliangku" to "xlk"))))
            val recs = listOf(
                IMEPackStore.DomainRecommendation("tech-semi", "1", rec1Bytes.size.toLong(), IMEPackStore.sha256Hex(rec1Bytes), "https://example.com/a.pack"),
                IMEPackStore.DomainRecommendation("tech-ai", "1", rec2Bytes.size.toLong(), IMEPackStore.sha256Hex(rec2Bytes), "https://example.com/b.pack"),
                IMEPackStore.DomainRecommendation("tech-db", "1", rec3Bytes.size.toLong(), IMEPackStore.sha256Hex(rec3Bytes), "https://example.com/c.pack")
            )
            store.saveRecommendations(source, 1uL, recs)
            store.installDomain(recs[0], rec1Bytes)
            store.installDomain(recs[1], rec2Bytes)
            store.installDomain(recs[2], rec3Bytes)

            val domSync1 = BasePackHttpClient.syncUserDomains(
                manifestUrl = "$baseUrl/api/compute/ime/domains/manifest",
                packUrlFor = { "$baseUrl${it.path}" },
                store = store,
                bearerToken = "test-token"
            )
            check(domSync1 == BasePackSyncResult.UPDATED)
            // 2 user domains FIRST + 2 recommended domains filling up to MAX_DOMAINS=4
            check(store.installedDomainIds() == listOf("user-med", "user-legal", "tech-semi", "tech-ai")) {
                "Unexpected domain priority order: ${store.installedDomainIds()}"
            }

            // Updating recommendations MUST NOT prune user-*.pack!
            store.saveRecommendations(source, 1uL, listOf(recs[0]))
            check(store.domainFile("user-med").isFile && store.domainFile("user-legal").isFile)
            check(store.installedDomainIds() == listOf("user-med", "user-legal", "tech-semi"))

            // Deleting user-med on desktop prunes user-med.pack while keeping user-legal & recommended!
            userDomainManifestRef.set(
                IMEPackStore.serializeUserDomainManifest(
                    UserDomainManifest(
                        schema = 1,
                        revision = "u-rev2",
                        packs = listOf(
                            UserDomainEntry("user-legal", "user-legal.pack", userDomainB.size.toLong(), IMEPackStore.sha256Hex(userDomainB), "/api/compute/ime/domains/user-legal.pack")
                        )
                    )
                )
            )
            val domSync2 = BasePackHttpClient.syncUserDomains(
                manifestUrl = "$baseUrl/api/compute/ime/domains/manifest",
                packUrlFor = { "$baseUrl${it.path}" },
                store = store,
                bearerToken = "test-token"
            )
            check(domSync2 == BasePackSyncResult.UPDATED)
            check(!store.domainFile("user-med").exists())
            check(store.domainFile("user-legal").isFile && store.domainFile("tech-semi").isFile)
            check(store.installedDomainIds() == listOf("user-legal", "tech-semi"))

            // Reject invalid user domain IDs (non user-* prefix or traversal)
            rejected {
                IMEPackStore.parseUserDomainManifest(
                    "{\"schema\":1,\"revision\":\"u-bad\",\"packs\":[{\"id\":\"tech-ai\",\"file\":\"tech-ai.pack\",\"bytes\":100,\"sha256\":\"${"a".repeat(64)}\",\"path\":\"/api/compute/ime/domains/tech-ai.pack\"}]}"
                )
            }
        } finally {
            server.stop(0)
        }

        // 6. UserLexiconStore O(1) wordCount & unsyncedWordCount
        val lexDir = Files.createTempDirectory("ime-lex-count").toFile()
        try {
            val lex = UserLexiconStore(lexDir)
            check(lex.wordCount() == 0 && lex.unsyncedWordCount() == 0)
            lex.recordCommit("测试词", "ceshici", null, false)
            lex.recordCommit("测试词", "ceshici", null, false)
            lex.recordCommit("新词条", "xincitiao", null, false)
            check(lex.wordCount() == 2 && lex.unsyncedWordCount() == 2)
            val pending = lex.pendingSyncEntries(16)
            check(pending.size == 1 && pending[0].text == "测试词")
            lex.markSynced(pending)
            check(lex.wordCount() == 2 && lex.unsyncedWordCount() == 1)
        } finally {
            lexDir.deleteRecursively()
        }
    } finally {
        tempRoot.deleteRecursively()
    }

    println("Optional packs, LAN user domains & O(1) dict status tests passed")
}

private fun testAIPredictControllerAndSlot2AntiFlicker() {
    // 1. Trigger guards
    fun triggers(
        raw: String = "jintianwanshang",
        enabled: Boolean = true,
        chinese: Boolean = true,
        composing: Boolean = true,
        secure: Boolean = false,
        voice: Boolean = false,
        drawer: Boolean = false,
        expanded: Boolean = false,
        trackpad: Boolean = false,
        atEnd: Boolean = true,
        backend: Boolean = true
    ) = AIPredictPolicy.shouldTrigger(
        enabled = enabled,
        effectiveChinese = chinese,
        composing = composing,
        secure = secure,
        voice = voice,
        drawerOpen = drawer,
        candidateExpanded = expanded,
        trackpadActive = trackpad,
        isCursorAtEnd = atEnd,
        rawPinyin = raw,
        backendAvailable = backend
    )
    check(triggers("jintian"))
    check(triggers("ni'hao'a"))
    check(!triggers("nihao"))        // < 6 clean chars
    check(!triggers("zhuang"))       // single 6-letter syllable
    check(!triggers("shuang"))       // single 6-letter syllable
    check(!triggers("jintian", enabled = false))
    check(!triggers("jintian", chinese = false))
    check(!triggers("jintian", composing = false))
    check(!triggers("jintian", secure = true))
    check(!triggers("jintian", voice = true))
    check(!triggers("jintian", drawer = true))
    check(!triggers("jintian", expanded = true))
    check(!triggers("jintian", trackpad = true))
    check(!triggers("jintian", atEnd = false))
    check(!triggers("jintian", backend = false))

    // 2. Deterministic 250ms debounce, cancel on keystroke, generation/raw guard, 32-entry 30s LRU cache
    var virtualNow = 10_000L
    data class ScheduledTask(val runAt: Long, val task: Runnable, var cancelled: Boolean = false)
    val scheduled = ArrayList<ScheduledTask>()
    val scheduler = AIPredictScheduler { delayMs, task ->
        val item = ScheduledTask(virtualNow + delayMs, task)
        scheduled.add(item)
        val cancel: () -> Unit = { item.cancelled = true }
        cancel
    }
    fun advanceTime(deltaMs: Long) {
        virtualNow += deltaMs
        val due = scheduled.filter { !it.cancelled && it.runAt <= virtualNow }
        scheduled.removeAll(due.toSet())
        for (item in due) {
            if (!item.cancelled) item.task.run()
        }
    }

    var fetchCalls = 0
    var cancelledFetches = 0
    var pendingResponder: ((String?) -> Unit)? = null
    val fetcher = AIPredictFetcher { req, onResult ->
        fetchCalls++
        var cancelled = false
        pendingResponder = { text ->
            if (!cancelled) onResult(text)
        }
        {
            cancelled = true
            cancelledFetches++
        }
    }
    val controller = AIPredictController(scheduler, fetcher, nowMs = { virtualNow })
    val delivered = ArrayList<Triple<Long, String, String>>()
    fun fireState(gen: Long, raw: String, ctx: String = "刚开完会，", secure: Boolean = false) {
        controller.onStateChanged(
            enabled = true,
            effectiveChinese = true,
            composing = true,
            secure = secure,
            voice = false,
            drawerOpen = false,
            candidateExpanded = false,
            trackpadActive = false,
            isCursorAtEnd = true,
            generation = gen,
            rawPinyin = raw,
            selectedPrefix = "",
            topLocal = listOf("本地候选"),
            contextBefore = ctx,
            backendAvailable = true
        ) { g, r, text ->
            delivered.add(Triple(g, r, text))
        }
    }

    // Rapid typing < 250ms apart: ZERO network calls sent!
    fireState(1L, "jintian")
    advanceTime(100L)
    fireState(2L, "jintianw")
    advanceTime(100L)
    fireState(3L, "jintianwan")
    advanceTime(249L)
    check(fetchCalls == 0)
    advanceTime(1L) // 250ms pause reached!
    check(fetchCalls == 1)

    // Keystroke while in-flight cancels request & drops late response
    val staleResponder = pendingResponder!!
    fireState(4L, "jintianwans")
    check(cancelledFetches == 1)
    staleResponder("过期结果")
    check(delivered.isEmpty())

    // Let gen=4 complete -> delivers & populates LRU cache
    advanceTime(250L)
    check(fetchCalls == 2)
    pendingResponder!!("今天晚上去哪儿吃饭")
    check(delivered == listOf(Triple(4L, "jintianwans", "今天晚上去哪儿吃饭")))

    // Re-trigger same key within 30s -> instant LRU cache hit, zero network call!
    delivered.clear()
    fireState(5L, "jintianwans")
    check(fetchCalls == 2 && delivered == listOf(Triple(5L, "jintianwans", "今天晚上去哪儿吃饭")))

    // After 30s TTL expires -> refetches!
    delivered.clear()
    advanceTime(30_001L)
    fireState(6L, "jintianwans")
    advanceTime(250L)
    check(fetchCalls == 3)
    pendingResponder!!("今天晚上去哪吃饭")
    check(delivered == listOf(Triple(6L, "jintianwans", "今天晚上去哪吃饭")))

    // 32-entry LRU eviction
    for (i in 0 until 35) {
        val raw = "ni'hao'a" + ('a' + (i % 26)) + ('a' + (i / 26))
        fireState(100L + i, raw)
        advanceTime(250L)
        pendingResponder!!("候选$i")
    }
    check(controller.cacheSize() == 32) { "Expected LRU cache capped at 32, got ${controller.cacheSize()}" }

    // Secure field clears cache immediately
    fireState(200L, "jintianwans", secure = true)
    check(controller.cacheSize() == 0)

    // 3. Slot #2 anti-flicker injection, dedup, 120ms mis-tap guard & self-learning commit
    val committedTexts = ArrayList<String>()
    val session = PinyinSession(
        commit = { committedTexts.add(it); true },
        delete = {},
        enter = {},
        overflow = {}
    )
    val lexDir = Files.createTempDirectory("ime-ai-learn").toFile()
    try {
        val lex = UserLexiconStore(lexDir)
        session.onCommit = { committed ->
            lex.recordCommit(committed.text, committed.keys, committed.previous, secure = false)
        }
        "jintianwan".forEach { session.type(it.toString()) }
        val gen = session.generation
        val local = listOf(
            Candidate("今天晚", 10, "晚", gen),
            Candidate("今天玩", 10, "玩", gen),
            Candidate("今天晚上", 10, "晚上", gen)
        )
        session.acceptPrepared(gen, local)

        // Same as Slot #1 -> rejected, Slot #1 untouched!
        check(!session.injectAICandidate(gen, "jintianwan", "今天晚"))
        check(session.allChoices.map { it.text } == listOf("今天晚", "今天玩", "今天晚上"))

        // Wrong generation or wrong raw -> rejected!
        check(!session.injectAICandidate(gen - 1, "jintianwan", "今天完"))
        check(!session.injectAICandidate(gen, "jintianwa", "今天完"))

        // Duplicate of index 2 -> deduplicated & placed at Slot #2 (index 1) with isAI = true; Slot #1 untouched!
        check(session.injectAICandidate(gen, "jintianwan", "今天晚上"))
        check(session.allChoices.map { it.text } == listOf("今天晚", "今天晚上", "今天玩"))
        check(!session.allChoices[0].isAI && session.allChoices[1].isAI && !session.allChoices[2].isAI)
        check(session.allChoices[1].consumed == 10)

        // CandidateBar interaction & scrollX <= 4dp guard
        check(AIPredictPolicy.canInjectInBar(isUserInteracting = false, scrollXPx = 0, maxScrollPx = 12))
        check(AIPredictPolicy.canInjectInBar(isUserInteracting = false, scrollXPx = 12, maxScrollPx = 12))
        check(!AIPredictPolicy.canInjectInBar(isUserInteracting = true, scrollXPx = 0, maxScrollPx = 12))
        check(!AIPredictPolicy.canInjectInBar(isUserInteracting = false, scrollXPx = 13, maxScrollPx = 12))

        // 120ms mis-tap guard
        val aiItem = session.allChoices[1]
        val localItem = session.allChoices[0]
        check(AIPredictPolicy.isTapBlockedByMistapGuard(aiItem, aiInsertedAtMs = 5000L, nowMs = 5000L))
        check(AIPredictPolicy.isTapBlockedByMistapGuard(aiItem, aiInsertedAtMs = 5000L, nowMs = 5119L))
        check(!AIPredictPolicy.isTapBlockedByMistapGuard(aiItem, aiInsertedAtMs = 5000L, nowMs = 5120L))
        check(!AIPredictPolicy.isTapBlockedByMistapGuard(localItem, aiInsertedAtMs = 5000L, nowMs = 5010L))

        // Selecting AI candidate commits & records in UserLexiconStore for 0ms local recall!
        check(session.choose(aiItem))
        check(committedTexts == listOf("今天晚上"))
        check("今天晚上" in lex.learnedExactWords("jintianwan", 4))
    } finally {
        lexDir.deleteRecursively()
    }

    println("AIPredictController, Slot #2 anti-flicker & 120ms mis-tap guard tests passed")
}

private fun testTouchGrid() {
    var points = 0L
    var layouts = 0
    for (width in listOf(320, 360, 412, 800)) {
        val landscape = width == 800
        val height = IMELayoutSpec.bodyDp(landscape)
        val rowH = IMELayoutSpec.keyRowDp(landscape).toFloat()
        for (mode in OneHandedMode.entries) {
            val span = IMELayoutSpec.computeOneHandedSpan(width.toFloat(), mode, 1f)
            for (page in KeyboardPage.entries) for (secure in listOf(false, true)) {
                val letters = page == KeyboardPage.LETTERS
                val rows = when (page) {
                    KeyboardPage.LETTERS -> IMEKeyboardLayoutSpec.lettersRows()
                    KeyboardPage.NUMBERS -> IMEKeyboardLayoutSpec.numbersRows(!secure)
                    KeyboardPage.SYMBOLS -> IMEKeyboardLayoutSpec.symbolsRows(!secure)
                    KeyboardPage.NUMPAD -> emptyList()
                }
                for (composing in listOf(false, true)) {
                    if (composing && (!letters || secure)) continue
                    val grid = TouchGrid(span, rowH, 1f, IMELayoutSpec.keyVerticalInsetDp(landscape), page)
                    var slots = 0
                    for (row in 0..3) {
                        val weights = when {
                            page == KeyboardPage.NUMPAD -> listOf(1.25f, 1.25f, 1.25f, 1.15f)
                            row == 3 && secure -> listOf(1.42f, 1.05f, 5.63f, 1.90f)
                            row == 3 -> listOf(1.42f, 1.05f, 4.35f, 1.28f, 1.90f)
                            row == 2 -> {
                                val weight = when (rows[row].size) {
                                    5 -> 1.4f
                                    9 -> 0.78f
                                    else -> 1f
                                }
                                listOf(1.48f) + rows[row].map { weight } + 1.48f
                            }
                            else -> rows[row].map { 1f }
                        }
                        val tokens = when {
                            !letters || row == 3 -> List(weights.size) { null }
                            row == 2 -> listOf(if (composing) '\'' else null) + rows[row].map { it.single() } + null
                            else -> rows[row].map { it.single() }
                        }
                        grid.addRow(row, weights, tokens, slots)
                        slots += weights.size
                    }
                    layouts++
                    val mask = if (composing) PinyinContinuationSpec.validContinuationMask("n") else 0
                    fun verify(x: Float, y: Float) {
                        points++
                        val hit = grid.hit(x, y) { mask }
                        check(hit.slot in 0 until slots)
                        val row = (y / rowH).toInt().coerceIn(0, 3)
                        val cells = grid.rows[row]
                        val face = cells.firstOrNull { it.contains(x, y) }
                        if (face != null) check(hit === face)
                        if (!letters || row == 3) {
                            check(hit in cells)
                            return
                        }
                        val left = cells.first()
                        val right = cells.last()
                        when {
                            row == 1 && x < left.left -> check(hit.token == 'a')
                            row == 1 && x >= right.right -> check(hit.token == 'l')
                            row == 2 && x < left.left -> check(hit === left)
                            row == 2 && x >= right.right -> check(hit === right)
                            row == 2 && x >= left.right && x < cells[1].left -> {
                                val apostrophe = composing && x < (left.right + cells[1].left) / 2
                                check(hit.token == if (apostrophe) '\'' else 'z')
                            }
                            row == 2 && x >= cells[cells.lastIndex - 1].right && x < right.left -> check(hit.token == 'm')
                            face == null -> check(hit.token != null) { "function in gap at $x,$y" }
                        }
                    }
                    if (letters && width == 360 && mode == OneHandedMode.NORMAL) {
                        for (y in listOf(61f, 119f)) {
                            check(grid.hit(1f, y) { mask }.token == 'a')
                            check(grid.hit(359f, y) { mask }.token == 'l')
                        }
                    }
                    for (y in 0 until height) for (x in span.contentLeftPx.toInt() until span.contentRightPx.toInt()) {
                        verify(x.toFloat(), y.toFloat())
                    }
                    for (row in grid.rows) for ((a, b) in row.zipWithNext()) {
                        for (x in listOf(a.right, (a.right + b.left) / 2, b.left)) {
                            for (y in 0 until height) verify(x, y.toFloat())
                        }
                    }
                }
            }
        }
    }
    println("Touch grid passed: $layouts layouts, $points points")
}

private fun testConcurrentTouches() {
    fun press(value: String, kind: KeyKind = KeyKind.CHAR) = KeyPress().apply {
        begin(1, KeySnapshot(kind, value, value, 0, 0, KeyboardPage.LETTERS))
    }
    val held = mutableListOf<KeyPress>()
    val output = StringBuilder()
    fun commit(key: KeyPress) {
        key.settle()?.let { output.append(it.value) }
    }
    fun down(key: KeyPress) {
        for (other in held) if (other.precedes(key)) commit(other)
        held.add(key)
    }
    fun up(key: KeyPress) {
        held.remove(key)
        commit(key)
    }
    for (word in listOf("ni", "niha")) {
        output.clear()
        word.forEach { down(press(it.toString())) }
        while (held.isNotEmpty()) up(held.last())
        check(output.toString() == word)
    }
    output.clear()
    val shift = press("Shift", KeyKind.SHIFT)
    down(shift)
    down(press("a"))
    down(press("b"))
    up(shift)
    check(shift.usedAsChord)
    down(press("c"))
    while (held.isNotEmpty()) up(held.last())
    check(output.toString() == "ABc")
    val modifiers = ShiftState()
    check(press("Shift", KeyKind.SHIFT).settle()?.kind == KeyKind.SHIFT)
    modifiers.tap(100)
    check(modifiers.shift && !modifiers.locked)
    modifiers.tap(499)
    check(modifiers.locked)
    modifiers.tap(600)
    check(!modifiers.shift && !modifiers.locked)
    modifiers.tap(1000)
    modifiers.tap(1400)
    check(!modifiers.locked)
    val switch = press("123", KeyKind.PAGE_NUMBERS)
    val pending = press("q")
    check(switch.precedes(pending) && switch.settle()?.kind == KeyKind.PAGE_NUMBERS)
    val rebuilt = pending.down.copy(page = KeyboardPage.NUMBERS, value = "1")
    check(pending.layoutVersion == 1L && rebuilt.page != pending.down.page)
    check(!pending.canCalibrate(rebuilt.page, false, "", "n"))
    check(!pending.canCalibrate(KeyboardPage.LETTERS, true, "", "n"))
    check(!pending.canCalibrate(KeyboardPage.LETTERS, false, "n", "n"))
    check(pending.canCalibrate(KeyboardPage.LETTERS, false, "", "n"))
    check(pending.settle()?.value == "q" && pending.settle() == null)
    val counts = PressedCounts()
    counts.move(null, 8)
    counts.move(null, 8)
    check(counts[8] == 2)
    counts.move(8, null)
    check(counts[8] == 1)
    counts.move(8, 3)
    check(counts[8] == 0 && counts[3] == 1)
    counts.clear()
    check(counts[3] == 0)
    val repeat = DeleteRepeat()
    for (key in listOf(press("a"), press(" ", KeyKind.SPACE))) {
        repeat.start(5)
        check(!repeat.interrupt(shift.down) && repeat.pointerId == 5)
        check(repeat.interrupt(key.down) && repeat.pointerId == -1)
        check(!repeat.interrupt(key.down) && repeat.pointerId == -1)
    }
    for (x in -24..384) check(insideTypingBounds(x.toFloat(), x * 0.65f, 360, 248, 1f))
    check(insideTypingBounds(-24f, -28f, 360, 248, 1f))
    check(insideTypingBounds(384f, 268f, 360, 248, 1f))
    check(!insideTypingBounds(385f, 100f, 360, 248, 1f))
    check(!insideTypingBounds(200f, -29f, 360, 248, 1f))

    fun insideShift(x: Float) = insideControlBounds(x, 150f, 0f, 120f, 52f, 180f, 1f)
    check(insideShift(72f) && !insideShift(72.1f) && insideShift(50f))

    val pointers = PointerPartition()
    fun touch(id: Int, y: Float) {
        val snap = IMELayoutSpec.shouldSnapBottomChinTouch(false, 18, 296f, y, 1f)
        pointers.begin(id, snap || (y >= 48 && y < 296))
    }
    touch(7, 120f)
    touch(31, 308f)
    check(pointers.owned == setOf(7, 31))
    pointers.end(7)
    touch(7, 20f)
    check(pointers.includes(31, true) && pointers.includes(7, false))
    touch(2, 309f)
    touch(4, 0f)
    val ids = listOf(31, 7, 2, 4)
    check(ids.filter { pointers.includes(it, false) } == listOf(7, 2, 4))
    check(ids.filter { pointers.includes(it, true) } == listOf(31))
    fun route(changed: Int, keyboard: Boolean): Pair<Int, Int>? {
        pointers.route(ids.size, changed, keyboard, ids::get) { count, index -> return count to index }
        return null
    }
    check(route(0, false) == null && route(0, true) == (1 to 0))
    check(route(3, true) == null && route(3, false) == (3 to 2))
    check(route(-1, true) == (1 to 0) && route(-1, false) == (3 to 0))
    pointers.begin(2, true)
    check(route(2, true) == (2 to 1) && route(2, false) == null)
    check(route(3, false) == (2 to 1))
    pointers.clear()
    check(pointers.bits == 0 && pointers.owned.isEmpty())
}
