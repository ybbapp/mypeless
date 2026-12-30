package dev.mygo

import java.io.ByteArrayOutputStream
import java.io.File
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.security.MessageDigest
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicReference

/**
 * Standalone Kotlin unit test & benchmark suite for PinyinDecoder typo tolerance,
 * fuzzy initials, low-conflict ranking gates, and incremental prefix cache.
 *
 * Kept separate from PinyinTest.kt and wrapped in `object PinyinTypoTest` to avoid
 * any top-level `main` or merge conflict with concurrent work.
 */
object PinyinTypoTest {
    private data class WordRow(
        val text: String,
        val freq: Int,
        val full: String,
        val short: String
    )

    private fun ByteArray.rehash(): ByteArray {
        fill(0, 64, 96)
        MessageDigest.getInstance("SHA-256").digest(this).copyInto(this, 64)
        return this
    }

    private fun buildMpy1(rows: List<WordRow>): ByteArray {
        val sortedRows = rows.sortedWith { a, b ->
            val t = compareUTF8(a.text, b.text)
            if (t != 0) t else compareUTF8(a.full, b.full)
        }
        val wordFreq = LinkedHashMap<String, Int>()
        for (r in sortedRows) {
            wordFreq.putIfAbsent(r.text, r.freq)
        }
        val words = wordFreq.keys.sortedWith { a, b -> compareUTF8(a, b) }
        val wordIndex = words.withIndex().associate { it.value to it.index }

        val pool = ByteArrayOutputStream()
        fun addPool(s: String): Pair<Int, Int> {
            val b = s.toByteArray(Charsets.UTF_8)
            val off = pool.size()
            pool.write(b)
            return off to b.size
        }

        val wordTable = ByteBuffer.allocate(words.size * 24).order(ByteOrder.LITTLE_ENDIAN)
        for (w in words) {
            val (off, len) = addPool(w)
            wordTable.putInt(off).putShort(len.toShort()).putShort(0)
            wordTable.putInt(wordFreq[w]!!).putInt(0).putShort(0).putShort(0).putInt(0)
        }
        val readTable = ByteBuffer.allocate(sortedRows.size * 16).order(ByteOrder.LITTLE_ENDIAN)
        for (r in sortedRows) {
            val (fo, fl) = addPool(r.full)
            val (so, sl) = addPool(r.short)
            readTable.putInt(wordIndex[r.text]!!).putInt(fo).putInt(so).put(fl.toByte()).put(sl.toByte()).putShort(0)
        }
        fun sortedIndex(short: Boolean): ByteArray {
            val order = sortedRows.indices.sortedWith { a, b ->
                val l = if (short) sortedRows[a].short else sortedRows[a].full
                val r = if (short) sortedRows[b].short else sortedRows[b].full
                val c = compareUTF8(l, r)
                if (c != 0) c else a.compareTo(b)
            }
            val buf = ByteBuffer.allocate(order.size * 8).order(ByteOrder.LITTLE_ENDIAN)
            var start = 0
            while (start < order.size) {
                val end = minOf(start + 256, order.size)
                var best = order[start]
                for (j in start + 1 until end) {
                    val cand = order[j]
                    val bf = sortedRows[best].freq
                    val cf = sortedRows[cand].freq
                    if (cf > bf || (cf == bf && cand < best)) best = cand
                }
                for (j in start until end) buf.putInt(order[j]).putInt(best)
                start = end
            }
            return buf.array()
        }
        val fullIndex = sortedIndex(false)
        val shortIndex = sortedIndex(true)
        val wordsOff = 96
        val readsOff = wordsOff + wordTable.capacity()
        val fullOff = readsOff + readTable.capacity()
        val shortOff = fullOff + fullIndex.size
        val poolOff = shortOff + shortIndex.size
        val total = poolOff + pool.size()
        val header = ByteBuffer.allocate(96).order(ByteOrder.LITTLE_ENDIAN)
        header.put("MPY1".toByteArray(Charsets.US_ASCII)).putShort(1).put(0).put(96)
        header.putInt(1).putInt(total).putLong(1)
        header.putInt(words.size).putInt(sortedRows.size).putInt(0).putInt(pool.size())
        return (header.array() + wordTable.array() + readTable.array() + fullIndex + shortIndex + pool.toByteArray()).rehash()
    }

    private fun runSuite(decoder: PinyinDecoder, label: String, basePack: PinyinPack, isRealPack: Boolean) {
        val mustContain = listOf(
            Triple("buhaoyisu", "不好意思", 0),
            Triple("shnme", "什么", 0),
            Triple("sheme", "什么", 0),
            Triple("wanshag", "晚上", 0),
            Triple("jintiant", "今天", 0),
            Triple("nihaob", "你好", 1),
            Triple("nihaoi", "你好", 0),
            Triple("womrn", "我们", 0),
            Triple("shenmr", "什么", 0),
            Triple("zhidso", "知道", 0),
            Triple("nihoa", "你好", 0),
            Triple("xieixe", "谢谢", 0),
            Triple("wmoen", "我们", 0),
            Triple("zhedne", "真的", 0),
            Triple("nnihao", "你好", 0),
            Triple("hso", "好", 0),
            Triple("luli", "努力", 3),
            Triple("sihou", "时候", 2),
            Triple("shenm", "什么", 1)
        )

        println("[$label] Recall & ranking verification:")
        for ((query, want, maxIdx) in mustContain) {
            val cands = decoder.decode(query, 1L, limit = 16)
            val idx = cands.indexOfFirst { it.text == want }
            val preview = cands.take(5).joinToString(", ") { "${it.text}(${it.consumed})" }
            println(String.format("  %-10s -> want %-6s got idx=%-2s [%s]", query, want, if (idx >= 0) idx.toString() else "MISS", preview))
            check(idx in 0..maxIdx) { "$label '$query' expected '$want' at idx <= $maxIdx, got [$preview]" }
        }

        // Exact-match #1 preservation
        for ((query, wantFirst) in listOf(
            "nihao" to "你好",
            "women" to "我们",
            "zhongguo" to "中国",
            "luli" to "炉里"
        )) {
            val first = decoder.decode(query, 2L, limit = 16).firstOrNull()?.text.orEmpty()
            check(first == wantFirst) { "$label exact '$query' expected #1='$wantFirst', got '$first'" }
        }
        val luliTop = decoder.decode("luli", 3L, limit = 16).map { it.text }
        check("炉里" in luliTop.take(2) && "陆离" in luliTop.take(2)) {
            "$label 'luli' expected 炉里/陆离 in top 2, got ${luliTop.take(5)}"
        }

        if (isRealPack) {
            val hayan = decoder.decode("hayan", 4L, limit = 16).map { it.text }
            check("发言" in hayan || "发扬" in hayan) { "$label 'hayan' f<->h fuzzy expected 发言/发扬, got ${hayan.take(6)}" }
        } else {
            val longTypo = decoder.decode("jintiantianqizhenhso", 4L, limit = 16)
            check(longTypo.firstOrNull()?.text == "今天天气真好") {
                "$label long typo 'jintiantianqizhenhso' expected 今天天气真好, got ${longTypo.take(3).map { it.text }}"
            }
            val hayan = decoder.decode("hayan", 5L, limit = 16).map { it.text }
            check("发言" in hayan) { "$label 'hayan' f<->h fuzzy expected 发言, got ${hayan.take(6)}" }
        }

        // Incremental single-session prefix cache equivalence & generation restamping
        val fresh = PinyinDecoder(basePack, null)
        val steps = listOf("z", "zh", "zho", "zhon", "zhong", "zhongg", "zhonggu", "zhongguo")
        for ((i, s) in steps.withIndex()) {
            val gen = 100L + i
            val got = decoder.decode(s, gen, limit = 16).map { "${it.text}:${it.consumed}:${it.generation}" }
            val exp = fresh.decode(s, gen, limit = 16).map { "${it.text}:${it.consumed}:${it.generation}" }
            check(got == exp) { "$label prefix cache mismatch at '$s': got ${got.take(5)} vs ${exp.take(5)}" }
        }
        val repeated = decoder.decode("zhongguo", 999L, limit = 16)
        check(repeated.firstOrNull()?.text == "中国" && repeated.all { it.generation == 999L }) {
            "$label exact cache hit must restamp generation"
        }
        check(decoder.decode("", 1000L, limit = 16).isEmpty()) { "$label empty decode must return empty" }
        check(decoder.decode("nihao", 1001L, limit = 16).firstOrNull()?.text == "你好") {
            "$label non-prefix decode after clear must succeed"
        }

        // Thread-safety smoke test
        val pool = Executors.newFixedThreadPool(4)
        val latch = CountDownLatch(24)
        val err = AtomicReference<Throwable?>(null)
        val queries = listOf("buhaoyisu", "shnme", "wanshag", "jintiant", "luli", "nihao", "women", "zhongguo")
        for (i in 0 until 24) {
            pool.execute {
                try {
                    val out = decoder.decode(queries[i % queries.size], 2000L + i, limit = 16)
                    check(out.isNotEmpty()) { "empty result for ${queries[i % queries.size]}" }
                } catch (t: Throwable) {
                    err.compareAndSet(null, t)
                } finally {
                    latch.countDown()
                }
            }
        }
        latch.await()
        pool.shutdown()
        err.get()?.let { throw it }

        // Benchmark
        val benchQueries = listOf(
            "buhaoyisu", "shnme", "sheme", "wanshag", "jintiant",
            "womrn", "shenmr", "zhidso", "nihoa", "xieixe",
            "wmoen", "zhedne", "nnihao", "luli", "hso",
            "nihao", "women", "zhongguo"
        )
        for (q in benchQueries) decoder.decode(q, 0L, limit = 16)
        val rounds = 5
        val perQuery = LinkedHashMap<String, Double>()
        var totalMs = 0.0
        for (q in benchQueries) {
            var qMs = 0.0
            for (r in 0 until rounds) {
                decoder.decode("a", 0L, limit = 16)
                val t0 = System.nanoTime()
                decoder.decode(q, r.toLong(), limit = 16)
                qMs += (System.nanoTime() - t0) / 1_000_000.0
            }
            val avg = qMs / rounds
            perQuery[q] = avg
            totalMs += avg
        }
        val overallAvg = totalMs / benchQueries.size
        println("[$label] Cold-cache decode avg: ${String.format("%.3f", overallAvg)} ms across ${benchQueries.size} queries ($rounds rounds each):")
        for ((q, ms) in perQuery) {
            println(String.format("  %-10s %6.3f ms", q, ms))
        }
        var incTotal = 0.0
        val incRounds = 10
        for (r in 0 until incRounds) {
            decoder.decode("", 0L, limit = 16)
            val t0 = System.nanoTime()
            for (s in steps) decoder.decode(s, r.toLong(), limit = 16)
            incTotal += (System.nanoTime() - t0) / 1_000_000.0 / steps.size
        }
        println("[$label] Incremental typing avg (z..zhongguo): ${String.format("%.3f", incTotal / incRounds)} ms/keystroke")
    }

    @JvmStatic
    fun main(args: Array<String>) {
        val rows = listOf(
            WordRow("不好意思", 150_000, "buhaoyisi", "bhys"),
            WordRow("不好", 50_000, "buhao", "bh"),
            WordRow("艺术", 30_000, "yishu", "ys"),
            WordRow("什么", 400_000, "shenme", "sm"),
            WordRow("晚上", 98_266, "wanshang", "ws"),
            WordRow("今天", 260_000, "jintian", "jt"),
            WordRow("今天听", 972, "jintianting", "jtt"),
            WordRow("天气", 70_000, "tianqi", "tq"),
            WordRow("真好", 50_000, "zhenhao", "zh"),
            WordRow("我们", 1_500_000, "women", "wm"),
            WordRow("知道", 300_000, "zhidao", "zd"),
            WordRow("你好", 500_000, "nihao", "nh"),
            WordRow("你好不", 958, "nihaobu", "nhb"),
            WordRow("谢谢", 200_000, "xiexie", "xx"),
            WordRow("真的", 481_893, "zhende", "zd"),
            WordRow("中国", 438_875, "zhongguo", "zg"),
            WordRow("炉里", 874, "luli", "ll"),
            WordRow("陆离", 828, "luli", "ll"),
            WordRow("努力", 143_407, "nuli", "nl"),
            WordRow("死后", 18_000, "sihou", "sh"),
            WordRow("时候", 250_000, "shihou", "sh"),
            WordRow("好", 6_427_295, "hao", "h"),
            WordRow("神", 20_000, "shen", "s"),
            WordRow("发言", 120_000, "fayan", "fy"),
            WordRow("设", 12_362, "she", "s"),
            WordRow("么", 117_392, "me", "m"),
            WordRow("他", 1_433_774, "ta", "t"),
            WordRow("吧", 1_600_248, "ba", "b"),
            WordRow("哦", 171_909, "o", "o"),
            WordRow("还是", 1_251_990, "haishi", "hs"),
            WordRow("速", 9_119, "su", "s"),
            WordRow("一", 500_000, "yi", "y"),
            WordRow("不", 500_000, "bu", "b"),
            WordRow("啊", 100_000, "a", "a")
        )
        val fixturePack = PinyinPack(ByteBuffer.wrap(buildMpy1(rows)), false)
        runSuite(PinyinDecoder(fixturePack, null), "fixture", fixturePack, isRealPack = false)
        println("Fixture tests passed!")

        val packPath = if (args.isNotEmpty()) args[0] else "${System.getProperty("user.home")}/Library/Caches/mypeless/ime/v2/base-zh.pack"
        val packFile = File(packPath)
        if (packFile.exists()) {
            val realPack = PinyinPack.open(packFile, false)
            runSuite(PinyinDecoder(realPack, null), "base-zh.pack", realPack, isRealPack = true)
            println("Real base-zh.pack tests passed!")
        } else {
            println("SKIP real base-zh.pack (not found at $packPath)")
        }
    }
}
