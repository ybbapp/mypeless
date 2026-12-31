package dev.mygo

import java.io.File
import java.util.Locale
import kotlin.math.ceil
import kotlin.system.exitProcess

/**
 * Standalone real-pack benchmark harness for Android `PinyinDecoder` + `LanguageModelPack` (MLM1).
 *
 * Compile & run from `internal/mobileapp/android`:
 *   kotlinc -Werror PinyinPack.kt AssocPack.kt LanguageModelPack.kt PinyinDecoder.kt \
 *     test/LMBenchmark.kt -include-runtime -d /tmp/lm-bench-kotlin.jar && \
 *     java -cp /tmp/lm-bench-kotlin.jar dev.mygo.LMBenchmark
 */
object LMBenchmark {
    private data class BenchCase(
        val id: Int,
        val category: String,
        val pinyin: String,
        val expected: String
    )

    private data class ModeStats(
        val exactHits: Int,
        val exactTotal: Int,
        val charHits: Int,
        val charTotal: Int,
        val incSamples: Int,
        val incAvgMs: Double,
        val incP50Ms: Double,
        val incP95Ms: Double,
        val incMaxMs: Double,
        val coldAvgMs: Double,
        val coldP50Ms: Double,
        val coldP95Ms: Double,
        val coldMaxMs: Double,
        val outputs: List<String>
    )

    private data class CategoryStats(
        val category: String,
        val count: Int,
        val baseExact: Int,
        val lmExact: Int,
        val baseCharHits: Int,
        val lmCharHits: Int,
        val charTotal: Int
    )

    // Shared 60-sentence real-world long-pinyin benchmark corpus.
    // Kept bit-for-bit identical with internal/mobileapp/ios/MypelessKeyboardTests/LMBenchmark.swift.
    private val benchmarkCorpus: List<BenchCase> = listOf(
        // Category 1: Daily Conversation (15)
        BenchCase(1, "daily", "jintianwanshangqunachifan", "今天晚上去哪吃饭"),
        BenchCase(2, "daily", "woxiangxianheniquerenyixia", "我想先和你确认一下"),
        BenchCase(3, "daily", "buhaoyisigangcaizaikaihui", "不好意思刚才在开会"),
        BenchCase(4, "daily", "bangwodiandianwaimaiduojiabing", "帮我点点外卖多加冰"),
        BenchCase(5, "daily", "mingtianzaoshangjiudiankaihui", "明天早上九点开会"),
        BenchCase(6, "daily", "niyijingdaogongsilema", "你已经到公司了吗"),
        BenchCase(7, "daily", "zhoumowomenyiqiqukandianyingba", "周末我们一起去看电影吧"),
        BenchCase(8, "daily", "zhejiacantingdecaizhenhaochi", "这家餐厅的菜真好吃"),
        BenchCase(9, "daily", "qingshaodengyixiawomashanggeinihuifu", "请稍等一下我马上给你回复"),
        BenchCase(10, "daily", "gangcaimangzhechulishiqingmeikanshouji", "刚才忙着处理事情没看手机"),
        BenchCase(11, "daily", "jintianxiabanhoudaiyibeikafeihuijia", "今天下班后带一杯咖啡回家"),
        BenchCase(12, "daily", "mingtianxiayujidechumenyaodaisan", "明天下雨记得出门要带伞"),
        BenchCase(13, "daily", "wozuijinzhengzaixuexizuojiachangcai", "我最近正在学习做家常菜"),
        BenchCase(14, "daily", "xiexienidezhaoguxiaciyoukongzaichifan", "谢谢你的照顾下次有空再吃饭"),
        BenchCase(15, "daily", "lushangduchekenengyaochidaoshifenzhong", "路上堵车可能要迟到十分钟"),

        // Category 2: Modern Tech / AI / Work (15)
        BenchCase(16, "tech", "damoxingdezhuyilijizhi", "大模型的注意力机制"),
        BenchCase(17, "tech", "zhegetishicixiaoguobucuo", "这个提示词效果不错"),
        BenchCase(18, "tech", "shoujishurufacikuzidongtongbu", "手机输入法词库自动同步"),
        BenchCase(19, "tech", "xianzaibaxinbanbenfabudaozhengshihuanjing", "现在把新版本发布到正式环境"),
        BenchCase(20, "tech", "weifuwujiagousheji", "微服务架构设计"),
        BenchCase(21, "tech", "xiangliangshujukudechengbenhejiansuosudu", "向量数据库的成本和检索速度"),
        BenchCase(22, "tech", "huidufabuzhiqianxianpaoyibianhuiguiceshi", "灰度发布之前先跑一遍回归测试"),
        BenchCase(23, "tech", "bendituiliyinqingdeyingjianjiasuxiaoguo", "本地推理引擎的硬件加速效果"),
        BenchCase(24, "tech", "dakaizhegewenjianjiajinxingdaimashencha", "打开这个文件夹进行代码审查"),
        BenchCase(25, "tech", "fuwuqifuzaijunhengyurongcuojizhi", "服务器负载均衡与容错机制"),
        BenchCase(26, "tech", "zhinengtikeyizidongdiaoyongwaibugongju", "智能体可以自动调用外部工具"),
        BenchCase(27, "tech", "qingbaerweimafadaogongzuoqunli", "请把二维码发到工作群里"),
        BenchCase(28, "tech", "jiekouliantiaowanchenghoumashangtijiaodaima", "接口联调完成后马上提交代码"),
        BenchCase(29, "tech", "neicunzhanyongguogaoxuyaozuoyicixingnengyouhua", "内存占用过高需要做一次性能优化"),
        BenchCase(30, "tech", "shujukusuoyinyouhuahouchaxunyanchixiajianghenduo", "数据库索引优化后查询延迟下降很多"),

        // Category 3: Homophone Disambiguation (15)
        BenchCase(31, "homophone", "jintiantianqizhenhao", "今天天气真好"),
        BenchCase(32, "homophone", "womendouhenxihuanzhegechanpin", "我们都很喜欢这个产品"),
        BenchCase(33, "homophone", "tashiyigefeichangyouxiudegongchengshi", "他是一个非常优秀的工程师"),
        BenchCase(34, "homophone", "qingxujiazhihengao", "情绪价值很高"),
        BenchCase(35, "homophone", "zhejianshiqingzhenshilingrenyiwai", "这件事情真是令人意外"),
        BenchCase(36, "homophone", "tamenzhengzaishangliangjiejuefangan", "他们正在商量解决方案"),
        BenchCase(37, "homophone", "qingzhuyibaohugerenyinsianquan", "请注意保护个人隐私安全"),
        BenchCase(38, "homophone", "womenxuyaojinkuaizuochuzhengquedejueding", "我们需要尽快做出正确的决定"),
        BenchCase(39, "homophone", "taduizhegexiangmufuchulehenduoxinxue", "他对这个项目付出了很多心血"),
        BenchCase(40, "homophone", "zhegefanganjianhualezhenggeliucheng", "这个方案简化了整个流程"),
        BenchCase(41, "homophone", "yinyuedejiezourangrenfeichangfangsong", "音乐的节奏让人非常放松"),
        BenchCase(42, "homophone", "shijianbugoulewomenyaozhuajinjindu", "时间不够了我们要抓紧进度"),
        BenchCase(43, "homophone", "zhecilvxinggeiwoliuxialeshenkeyinxiang", "这次旅行给我留下了深刻印象"),
        BenchCase(44, "homophone", "meigerendouyouzijideyoushihetedian", "每个人都有自己的优势和特点"),
        BenchCase(45, "homophone", "xuexiyimenxinjishuxuyaochixudejilei", "学习一门新技术需要持续的积累"),

        // Category 4: Compound Splits & Long Context Chains (15)
        BenchCase(46, "compound", "beijingdaxuejisuanjikexueyujishuxueyuan", "北京大学计算机科学与技术学院"),
        BenchCase(47, "compound", "zhongguorenminyinhangfabuzuixinzhengce", "中国人民银行发布最新政策"),
        BenchCase(48, "compound", "rengongzhinengjishuzhengzaigaibianshijie", "人工智能技术正在改变世界"),
        BenchCase(49, "compound", "shanghaihongqiaohuochezhandaojichanghenfangbian", "上海虹桥火车站到机场很方便"),
        BenchCase(50, "compound", "xinnengyuanqicheshichangzengzhangxunsu", "新能源汽车市场增长迅速"),
        BenchCase(51, "compound", "shuzihuazhuanxingtishengleqiyeyunyingxiaolv", "数字化转型提升了企业运营效率"),
        BenchCase(52, "compound", "diannaojianpanheshubiaodouxuyaodingqiqingli", "电脑键盘和鼠标都需要定期清理"),
        BenchCase(53, "compound", "wuliupeisongsudukuaiyijingqianshouwancheng", "物流配送速度快已经签收完成"),
        BenchCase(54, "compound", "changshijiankandiannaozhuyibaohushili", "长时间看电脑注意保护视力"),
        BenchCase(55, "compound", "xinwenfabuhuishangjieshaolezuixinjinzhan", "新闻发布会上介绍了最新进展"),
        BenchCase(56, "compound", "gongsiwenhuagulijishuchuangxinyutuanduihezuo", "公司文化鼓励技术创新与团队合作"),
        BenchCase(57, "compound", "xiandaishehuizhongxinxichuanbosudufeichangkuai", "现代社会中信息传播速度非常快"),
        BenchCase(58, "compound", "dianshangpingtaizaijieriqijiantuichudaliangyouhui", "电商平台在节日期间推出大量优惠"),
        BenchCase(59, "compound", "chengshigonggongjiaotongxitongyuelaiyuebianjie", "城市公共交通系统越来越便捷"),
        BenchCase(60, "compound", "womenjihuazaixiageyuewanchengsuoyoukaifarenwu", "我们计划在下个月完成所有开发任务")
    )

    private fun codePoints(s: String): IntArray = s.codePoints().toArray()

    private fun editDistance(a: String, b: String): Int {
        val sa = codePoints(a)
        val sb = codePoints(b)
        if (sa.isEmpty()) return sb.size
        if (sb.isEmpty()) return sa.size
        var prev = IntArray(sb.size + 1) { it }
        var curr = IntArray(sb.size + 1)
        for (i in 1..sa.size) {
            curr[0] = i
            val ca = sa[i - 1]
            for (j in 1..sb.size) {
                val cost = if (ca == sb[j - 1]) 0 else 1
                val del = prev[j] + 1
                val ins = curr[j - 1] + 1
                val sub = prev[j - 1] + cost
                curr[j] = minOf(del, minOf(ins, sub))
            }
            val tmp = prev
            prev = curr
            curr = tmp
        }
        return prev[sb.size]
    }

    private fun charHits(expected: String, got: String): Pair<Int, Int> {
        val total = expected.codePointCount(0, expected.length)
        val dist = editDistance(expected, got)
        return maxOf(0, total - dist) to total
    }

    private fun percentile(sorted: DoubleArray, p: Double): Double {
        if (sorted.isEmpty()) return 0.0
        val idx = (ceil(p * sorted.size.toDouble()).toInt() - 1).coerceIn(0, sorted.size - 1)
        return sorted[idx]
    }

    private fun jsonEscape(s: String): String {
        val sb = StringBuilder(s.length + 2)
        sb.append('"')
        for (ch in s) {
            when (ch) {
                '"' -> sb.append("\\\"")
                '\\' -> sb.append("\\\\")
                '\b' -> sb.append("\\b")
                '\u000C' -> sb.append("\\f")
                '\n' -> sb.append("\\n")
                '\r' -> sb.append("\\r")
                '\t' -> sb.append("\\t")
                else -> {
                    if (ch.code < 0x20) {
                        sb.append(String.format(Locale.US, "\\u%04x", ch.code))
                    } else {
                        sb.append(ch)
                    }
                }
            }
        }
        sb.append('"')
        return sb.toString()
    }

    private fun evaluate(
        decoder: PinyinDecoder,
        corpus: List<BenchCase>,
        warmupRounds: Int,
        benchRounds: Int
    ): ModeStats {
        val prefixSteps: List<List<String>> = corpus.map { item ->
            (1..item.pinyin.length).map { len -> item.pinyin.substring(0, len) }
        }

        for (w in 0 until warmupRounds) {
            for ((idx, item) in corpus.withIndex()) {
                decoder.decode("", 0L)
                for (step in prefixSteps[idx]) {
                    decoder.decode(step, w.toLong(), previous = "", limit = 32)
                }
                decoder.decode("", 0L)
                decoder.decode(item.pinyin, w.toLong(), previous = "", limit = 32)
            }
        }

        // 1. Incremental keystroke-by-keystroke typing latency (real interactive IME path).
        val outputs = Array(corpus.size) { "" }
        val totalKeystrokesPerRound = prefixSteps.sumOf { it.size }
        val incSamplesMs = DoubleArray(totalKeystrokesPerRound * benchRounds)
        var incIdx = 0

        for (round in 0 until benchRounds) {
            for ((idx, steps) in prefixSteps.withIndex()) {
                decoder.decode("", 0L)
                var lastTop = ""
                for (step in steps) {
                    val t0 = System.nanoTime()
                    val cands = decoder.decode(step, round.toLong(), previous = "", limit = 32)
                    val t1 = System.nanoTime()
                    incSamplesMs[incIdx++] = (t1 - t0) / 1_000_000.0
                    lastTop = cands.firstOrNull()?.text.orEmpty()
                }
                if (round == 0) {
                    outputs[idx] = lastTop
                }
            }
        }

        // 2. Cold full-sentence decode latency (cache cleared before entire sentence).
        val coldSamplesMs = DoubleArray(corpus.size * benchRounds)
        var coldIdx = 0

        for (round in 0 until benchRounds) {
            for ((idx, item) in corpus.withIndex()) {
                decoder.decode("", 0L)
                val t0 = System.nanoTime()
                val cands = decoder.decode(item.pinyin, round.toLong(), previous = "", limit = 32)
                val t1 = System.nanoTime()
                coldSamplesMs[coldIdx++] = (t1 - t0) / 1_000_000.0
                if (round == 0) {
                    val coldTop = cands.firstOrNull()?.text.orEmpty()
                    check(coldTop == outputs[idx]) {
                        "Incremental vs cold Top-1 mismatch on ${item.pinyin}: inc=${outputs[idx]} cold=$coldTop"
                    }
                }
            }
        }

        var exactHits = 0
        var totalCharHits = 0
        var totalChars = 0
        for ((idx, item) in corpus.withIndex()) {
            val got = outputs[idx]
            if (got == item.expected) exactHits++
            val (hits, total) = charHits(item.expected, got)
            totalCharHits += hits
            totalChars += total
        }

        val sortedInc = incSamplesMs.copyOf().also { it.sort() }
        val incAvgMs = if (incSamplesMs.isEmpty()) 0.0 else incSamplesMs.sum() / incSamplesMs.size.toDouble()
        val sortedCold = coldSamplesMs.copyOf().also { it.sort() }
        val coldAvgMs = if (coldSamplesMs.isEmpty()) 0.0 else coldSamplesMs.sum() / coldSamplesMs.size.toDouble()
        return ModeStats(
            exactHits = exactHits,
            exactTotal = corpus.size,
            charHits = totalCharHits,
            charTotal = totalChars,
            incSamples = incSamplesMs.size,
            incAvgMs = incAvgMs,
            incP50Ms = percentile(sortedInc, 0.50),
            incP95Ms = percentile(sortedInc, 0.95),
            incMaxMs = sortedInc.lastOrNull() ?: 0.0,
            coldAvgMs = coldAvgMs,
            coldP50Ms = percentile(sortedCold, 0.50),
            coldP95Ms = percentile(sortedCold, 0.95),
            coldMaxMs = sortedCold.lastOrNull() ?: 0.0,
            outputs = outputs.toList()
        )
    }

    private fun buildCategoryStats(
        corpus: List<BenchCase>,
        baseOutputs: List<String>,
        lmOutputs: List<String>
    ): List<CategoryStats> {
        val order = listOf("daily", "tech", "homophone", "compound")
        return order.map { cat ->
            var count = 0
            var baseExact = 0
            var lmExact = 0
            var baseChar = 0
            var lmChar = 0
            var charTotal = 0
            for ((idx, item) in corpus.withIndex()) {
                if (item.category != cat) continue
                count++
                if (baseOutputs[idx] == item.expected) baseExact++
                if (lmOutputs[idx] == item.expected) lmExact++
                val (bh, tot) = charHits(item.expected, baseOutputs[idx])
                val (lh, _) = charHits(item.expected, lmOutputs[idx])
                baseChar += bh
                lmChar += lh
                charTotal += tot
            }
            CategoryStats(cat, count, baseExact, lmExact, baseChar, lmChar, charTotal)
        }
    }

    private fun encodeModeJSON(m: ModeStats): String {
        val exactPct = if (m.exactTotal > 0) m.exactHits * 100.0 / m.exactTotal else 0.0
        val charPct = if (m.charTotal > 0) m.charHits * 100.0 / m.charTotal else 0.0
        val outs = m.outputs.joinToString(",") { jsonEscape(it) }
        return String.format(
            Locale.US,
            "{\"exact_hits\":%d,\"exact_total\":%d,\"exact_pct\":%.2f,\"char_hits\":%d,\"char_total\":%d,\"char_pct\":%.2f,\"inc_samples\":%d,\"inc_avg_ms\":%.4f,\"inc_p50_ms\":%.4f,\"inc_p95_ms\":%.4f,\"inc_max_ms\":%.4f,\"cold_avg_ms\":%.4f,\"cold_p50_ms\":%.4f,\"cold_p95_ms\":%.4f,\"cold_max_ms\":%.4f,\"outputs\":[%s]}",
            m.exactHits, m.exactTotal, exactPct,
            m.charHits, m.charTotal, charPct,
            m.incSamples, m.incAvgMs, m.incP50Ms, m.incP95Ms, m.incMaxMs,
            m.coldAvgMs, m.coldP50Ms, m.coldP95Ms, m.coldMaxMs, outs
        )
    }

    private fun buildJSONReport(
        distDir: String,
        baseBytes: Long,
        lmBytes: Long,
        lm: LanguageModelPack,
        warmupRounds: Int,
        benchRounds: Int,
        baseStats: ModeStats,
        lmStats: ModeStats,
        categories: List<CategoryStats>
    ): String {
        val corpusJSON = benchmarkCorpus.joinToString(",") { c ->
            "{\"id\":${c.id},\"category\":${jsonEscape(c.category)},\"pinyin\":${jsonEscape(c.pinyin)},\"expected\":${jsonEscape(c.expected)}}"
        }
        val catJSON = categories.joinToString(",") { c ->
            "{\"category\":${jsonEscape(c.category)},\"count\":${c.count},\"base_exact\":${c.baseExact},\"lm_exact\":${c.lmExact},\"base_char_hits\":${c.baseCharHits},\"lm_char_hits\":${c.lmCharHits},\"char_total\":${c.charTotal}}"
        }
        return buildString {
            appendLine("{")
            appendLine("  \"engine\": \"kotlin\",")
            appendLine("  \"dist\": ${jsonEscape(distDir)},")
            appendLine("  \"pack_info\": {")
            appendLine("    \"base_bytes\": $baseBytes,")
            appendLine("    \"lm_bytes\": $lmBytes,")
            appendLine("    \"lm_unigrams\": ${lm.unigramCount},")
            appendLine("    \"lm_bigrams\": ${lm.bigramCount},")
            appendLine("    \"lm_trigrams\": ${lm.trigramCount}")
            appendLine("  },")
            appendLine("  \"corpus_size\": ${benchmarkCorpus.size},")
            appendLine("  \"warmup_rounds\": $warmupRounds,")
            appendLine("  \"bench_rounds\": $benchRounds,")
            appendLine("  \"corpus\": [$corpusJSON],")
            appendLine("  \"base_only\": ${encodeModeJSON(baseStats)},")
            appendLine("  \"base_plus_lm\": ${encodeModeJSON(lmStats)},")
            appendLine("  \"by_category\": [$catJSON]")
            appendLine("}")
        }
    }

    @JvmStatic
    fun main(args: Array<String>) {
        var distDir = "${System.getProperty("user.home")}/Library/Application Support/Mypeless/ime/full"
        var warmupRounds = 2
        var benchRounds = 3
        var jsonOutPath: String? = null
        var maxP95Ms = 0.0
        var verbose = false

        var i = 0
        while (i < args.size) {
            when (args[i]) {
                "--dist" -> {
                    i++
                    if (i >= args.size) {
                        System.err.println("Error: --dist requires a directory path")
                        exitProcess(2)
                    }
                    distDir = args[i]
                }
                "--warmup" -> {
                    i++
                    val v = args.getOrNull(i)?.toIntOrNull()
                    if (v == null || v < 0) {
                        System.err.println("Error: --warmup requires a non-negative integer")
                        exitProcess(2)
                    }
                    warmupRounds = v
                }
                "--rounds" -> {
                    i++
                    val v = args.getOrNull(i)?.toIntOrNull()
                    if (v == null || v < 1) {
                        System.err.println("Error: --rounds requires a positive integer")
                        exitProcess(2)
                    }
                    benchRounds = v
                }
                "--json" -> {
                    i++
                    if (i >= args.size) {
                        System.err.println("Error: --json requires a file path")
                        exitProcess(2)
                    }
                    jsonOutPath = args[i]
                }
                "--max-p95-ms" -> {
                    i++
                    val v = args.getOrNull(i)?.toDoubleOrNull()
                    if (v == null || v < 0.0) {
                        System.err.println("Error: --max-p95-ms requires a non-negative number")
                        exitProcess(2)
                    }
                    maxP95Ms = v
                }
                "--verbose" -> verbose = true
                "--help", "-h" -> {
                    println("Usage: LMBenchmark [--dist <dir>] [--warmup <N>] [--rounds <N>] [--json <path>] [--max-p95-ms <ms>] [--verbose]")
                    exitProcess(0)
                }
                else -> {
                    System.err.println("Unknown argument: ${args[i]}")
                    exitProcess(2)
                }
            }
            i++
        }

        for (item in benchmarkCorpus) {
            require(item.pinyin.length <= 64) { "Pinyin exceeds 64-byte decoder limit: ${item.pinyin}" }
        }

        val baseFile = File(distDir, "base-zh.pack")
        val lmFile = File(distDir, "lm-zh.pack")
        if (!baseFile.isFile) {
            System.err.println("Error: base-zh.pack not found at ${baseFile.path}")
            exitProcess(1)
        }
        if (!lmFile.isFile) {
            System.err.println("Error: lm-zh.pack not found at ${lmFile.path}")
            exitProcess(1)
        }

        val basePack = PinyinPack.open(baseFile, personal = false)
        val lmPack = LanguageModelPack.open(lmFile, verifySha = false)

        val baseDecoder = PinyinDecoder(base = basePack, personal = null)
        val lmDecoder = PinyinDecoder(base = basePack, personal = null, lm = lmPack)

        val baseStats = evaluate(baseDecoder, benchmarkCorpus, warmupRounds, benchRounds)
        val lmStats = evaluate(lmDecoder, benchmarkCorpus, warmupRounds, benchRounds)
        val categories = buildCategoryStats(benchmarkCorpus, baseStats.outputs, lmStats.outputs)

        val baseExactPct = baseStats.exactHits * 100.0 / baseStats.exactTotal
        val baseCharPct = baseStats.charHits * 100.0 / baseStats.charTotal
        val lmExactPct = lmStats.exactHits * 100.0 / lmStats.exactTotal
        val lmCharPct = lmStats.charHits * 100.0 / lmStats.charTotal

        println(
            String.format(
                Locale.US,
                "[Kotlin] Pack dir: %s (base-zh=%.1f MiB, lm-zh=%d uni / %d bi / %d tri / %.1f MiB)",
                distDir,
                baseFile.length() / 1048576.0,
                lmPack.unigramCount,
                lmPack.bigramCount,
                lmPack.trigramCount,
                lmFile.length() / 1048576.0
            )
        )
        println(
            String.format(
                Locale.US,
                "[Kotlin] Corpus: %d sentences (%d chars), warmup=%d, rounds=%d (%d keystroke / %d cold samples)",
                benchmarkCorpus.size,
                baseStats.charTotal,
                warmupRounds,
                benchRounds,
                baseStats.incSamples,
                benchmarkCorpus.size * benchRounds
            )
        )
        println(
            String.format(
                Locale.US,
                "  base-zh only       | Exact: %2d/%2d (%5.1f%%) | Char: %3d/%3d (%5.1f%%) | key p50/p95/max: %.3f/%.3f/%.3f ms | cold p50/p95: %.3f/%.3f ms",
                baseStats.exactHits, baseStats.exactTotal, baseExactPct,
                baseStats.charHits, baseStats.charTotal, baseCharPct,
                baseStats.incP50Ms, baseStats.incP95Ms, baseStats.incMaxMs,
                baseStats.coldP50Ms, baseStats.coldP95Ms
            )
        )
        println(
            String.format(
                Locale.US,
                "  base-zh + lm-zh    | Exact: %2d/%2d (%5.1f%%) | Char: %3d/%3d (%5.1f%%) | key p50/p95/max: %.3f/%.3f/%.3f ms | cold p50/p95: %.3f/%.3f ms",
                lmStats.exactHits, lmStats.exactTotal, lmExactPct,
                lmStats.charHits, lmStats.charTotal, lmCharPct,
                lmStats.incP50Ms, lmStats.incP95Ms, lmStats.incMaxMs,
                lmStats.coldP50Ms, lmStats.coldP95Ms
            )
        )

        if (verbose) {
            println("\n[Kotlin] Per-sentence results:")
            for ((idx, item) in benchmarkCorpus.withIndex()) {
                val bOut = baseStats.outputs[idx]
                val lOut = lmStats.outputs[idx]
                val bMark = if (bOut == item.expected) "OK" else "XX"
                val lMark = if (lOut == item.expected) "OK" else "XX"
                println(
                    String.format(
                        Locale.US,
                        "  #%02d [%-9s] %-48s | exp=%s | base[%s]=%s | lm[%s]=%s",
                        item.id, item.category, item.pinyin, item.expected, bMark, bOut, lMark, lOut
                    )
                )
            }
        }

        if (jsonOutPath != null) {
            val json = buildJSONReport(
                distDir = distDir,
                baseBytes = baseFile.length(),
                lmBytes = lmFile.length(),
                lm = lmPack,
                warmupRounds = warmupRounds,
                benchRounds = benchRounds,
                baseStats = baseStats,
                lmStats = lmStats,
                categories = categories
            )
            File(jsonOutPath).writeText(json, Charsets.UTF_8)
        }

        if (maxP95Ms > 0.0 && lmStats.incP95Ms > maxP95Ms) {
            System.err.println(
                String.format(
                    Locale.US,
                    "FAIL [Kotlin]: base-zh + lm-zh incremental keystroke p95 %.3f ms exceeds budget %.3f ms",
                    lmStats.incP95Ms, maxP95Ms
                )
            )
            exitProcess(1)
        }
    }
}
