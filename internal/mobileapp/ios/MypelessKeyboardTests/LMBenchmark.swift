// Standalone real-pack benchmark harness for iOS PinyinDecoder + LanguageModelPack (MLM1).
//
// Compile & run from internal/mobileapp/ios on macOS:
//   swiftc -O -whole-module-optimization -swift-version 5 -warnings-as-errors \
//     MPYFile.swift AssocPack.swift LanguageModelPack.swift \
//     MypelessKeyboard/PinyinPack.swift MypelessKeyboard/KeyboardLayoutSpec.swift \
//     MypelessKeyboard/PinyinDecoder.swift \
//     MypelessKeyboardTests/LMBenchmark.swift \
//     -o /tmp/lm-bench-swift && /tmp/lm-bench-swift

import Foundation

private struct BenchCase {
    let id: Int
    let category: String
    let pinyin: String
    let expected: String
}

private struct ModeStats {
    let exactHits: Int
    let exactTotal: Int
    let charHits: Int
    let charTotal: Int
    let incSamples: Int
    let incAvgMs: Double
    let incP50Ms: Double
    let incP95Ms: Double
    let incMaxMs: Double
    let coldAvgMs: Double
    let coldP50Ms: Double
    let coldP95Ms: Double
    let coldMaxMs: Double
    let outputs: [String]
}

private struct CategoryStats {
    let category: String
    let count: Int
    let baseExact: Int
    let lmExact: Int
    let baseCharHits: Int
    let lmCharHits: Int
    let charTotal: Int
}

// Shared 60-sentence real-world long-pinyin benchmark corpus.
// Kept bit-for-bit identical with internal/mobileapp/android/test/LMBenchmark.kt.
private let benchmarkCorpus: [BenchCase] = [
    // Category 1: Daily Conversation (15)
    BenchCase(id: 1, category: "daily", pinyin: "jintianwanshangqunachifan", expected: "今天晚上去哪吃饭"),
    BenchCase(id: 2, category: "daily", pinyin: "woxiangxianheniquerenyixia", expected: "我想先和你确认一下"),
    BenchCase(id: 3, category: "daily", pinyin: "buhaoyisigangcaizaikaihui", expected: "不好意思刚才在开会"),
    BenchCase(id: 4, category: "daily", pinyin: "bangwodiandianwaimaiduojiabing", expected: "帮我点点外卖多加冰"),
    BenchCase(id: 5, category: "daily", pinyin: "mingtianzaoshangjiudiankaihui", expected: "明天早上九点开会"),
    BenchCase(id: 6, category: "daily", pinyin: "niyijingdaogongsilema", expected: "你已经到公司了吗"),
    BenchCase(id: 7, category: "daily", pinyin: "zhoumowomenyiqiqukandianyingba", expected: "周末我们一起去看电影吧"),
    BenchCase(id: 8, category: "daily", pinyin: "zhejiacantingdecaizhenhaochi", expected: "这家餐厅的菜真好吃"),
    BenchCase(id: 9, category: "daily", pinyin: "qingshaodengyixiawomashanggeinihuifu", expected: "请稍等一下我马上给你回复"),
    BenchCase(id: 10, category: "daily", pinyin: "gangcaimangzhechulishiqingmeikanshouji", expected: "刚才忙着处理事情没看手机"),
    BenchCase(id: 11, category: "daily", pinyin: "jintianxiabanhoudaiyibeikafeihuijia", expected: "今天下班后带一杯咖啡回家"),
    BenchCase(id: 12, category: "daily", pinyin: "mingtianxiayujidechumenyaodaisan", expected: "明天下雨记得出门要带伞"),
    BenchCase(id: 13, category: "daily", pinyin: "wozuijinzhengzaixuexizuojiachangcai", expected: "我最近正在学习做家常菜"),
    BenchCase(id: 14, category: "daily", pinyin: "xiexienidezhaoguxiaciyoukongzaichifan", expected: "谢谢你的照顾下次有空再吃饭"),
    BenchCase(id: 15, category: "daily", pinyin: "lushangduchekenengyaochidaoshifenzhong", expected: "路上堵车可能要迟到十分钟"),

    // Category 2: Modern Tech / AI / Work (15)
    BenchCase(id: 16, category: "tech", pinyin: "damoxingdezhuyilijizhi", expected: "大模型的注意力机制"),
    BenchCase(id: 17, category: "tech", pinyin: "zhegetishicixiaoguobucuo", expected: "这个提示词效果不错"),
    BenchCase(id: 18, category: "tech", pinyin: "shoujishurufacikuzidongtongbu", expected: "手机输入法词库自动同步"),
    BenchCase(id: 19, category: "tech", pinyin: "xianzaibaxinbanbenfabudaozhengshihuanjing", expected: "现在把新版本发布到正式环境"),
    BenchCase(id: 20, category: "tech", pinyin: "weifuwujiagousheji", expected: "微服务架构设计"),
    BenchCase(id: 21, category: "tech", pinyin: "xiangliangshujukudechengbenhejiansuosudu", expected: "向量数据库的成本和检索速度"),
    BenchCase(id: 22, category: "tech", pinyin: "huidufabuzhiqianxianpaoyibianhuiguiceshi", expected: "灰度发布之前先跑一遍回归测试"),
    BenchCase(id: 23, category: "tech", pinyin: "bendituiliyinqingdeyingjianjiasuxiaoguo", expected: "本地推理引擎的硬件加速效果"),
    BenchCase(id: 24, category: "tech", pinyin: "dakaizhegewenjianjiajinxingdaimashencha", expected: "打开这个文件夹进行代码审查"),
    BenchCase(id: 25, category: "tech", pinyin: "fuwuqifuzaijunhengyurongcuojizhi", expected: "服务器负载均衡与容错机制"),
    BenchCase(id: 26, category: "tech", pinyin: "zhinengtikeyizidongdiaoyongwaibugongju", expected: "智能体可以自动调用外部工具"),
    BenchCase(id: 27, category: "tech", pinyin: "qingbaerweimafadaogongzuoqunli", expected: "请把二维码发到工作群里"),
    BenchCase(id: 28, category: "tech", pinyin: "jiekouliantiaowanchenghoumashangtijiaodaima", expected: "接口联调完成后马上提交代码"),
    BenchCase(id: 29, category: "tech", pinyin: "neicunzhanyongguogaoxuyaozuoyicixingnengyouhua", expected: "内存占用过高需要做一次性能优化"),
    BenchCase(id: 30, category: "tech", pinyin: "shujukusuoyinyouhuahouchaxunyanchixiajianghenduo", expected: "数据库索引优化后查询延迟下降很多"),

    // Category 3: Homophone Disambiguation (15)
    BenchCase(id: 31, category: "homophone", pinyin: "jintiantianqizhenhao", expected: "今天天气真好"),
    BenchCase(id: 32, category: "homophone", pinyin: "womendouhenxihuanzhegechanpin", expected: "我们都很喜欢这个产品"),
    BenchCase(id: 33, category: "homophone", pinyin: "tashiyigefeichangyouxiudegongchengshi", expected: "他是一个非常优秀的工程师"),
    BenchCase(id: 34, category: "homophone", pinyin: "qingxujiazhihengao", expected: "情绪价值很高"),
    BenchCase(id: 35, category: "homophone", pinyin: "zhejianshiqingzhenshilingrenyiwai", expected: "这件事情真是令人意外"),
    BenchCase(id: 36, category: "homophone", pinyin: "tamenzhengzaishangliangjiejuefangan", expected: "他们正在商量解决方案"),
    BenchCase(id: 37, category: "homophone", pinyin: "qingzhuyibaohugerenyinsianquan", expected: "请注意保护个人隐私安全"),
    BenchCase(id: 38, category: "homophone", pinyin: "womenxuyaojinkuaizuochuzhengquedejueding", expected: "我们需要尽快做出正确的决定"),
    BenchCase(id: 39, category: "homophone", pinyin: "taduizhegexiangmufuchulehenduoxinxue", expected: "他对这个项目付出了很多心血"),
    BenchCase(id: 40, category: "homophone", pinyin: "zhegefanganjianhualezhenggeliucheng", expected: "这个方案简化了整个流程"),
    BenchCase(id: 41, category: "homophone", pinyin: "yinyuedejiezourangrenfeichangfangsong", expected: "音乐的节奏让人非常放松"),
    BenchCase(id: 42, category: "homophone", pinyin: "shijianbugoulewomenyaozhuajinjindu", expected: "时间不够了我们要抓紧进度"),
    BenchCase(id: 43, category: "homophone", pinyin: "zhecilvxinggeiwoliuxialeshenkeyinxiang", expected: "这次旅行给我留下了深刻印象"),
    BenchCase(id: 44, category: "homophone", pinyin: "meigerendouyouzijideyoushihetedian", expected: "每个人都有自己的优势和特点"),
    BenchCase(id: 45, category: "homophone", pinyin: "xuexiyimenxinjishuxuyaochixudejilei", expected: "学习一门新技术需要持续的积累"),

    // Category 4: Compound Splits & Long Context Chains (15)
    BenchCase(id: 46, category: "compound", pinyin: "beijingdaxuejisuanjikexueyujishuxueyuan", expected: "北京大学计算机科学与技术学院"),
    BenchCase(id: 47, category: "compound", pinyin: "zhongguorenminyinhangfabuzuixinzhengce", expected: "中国人民银行发布最新政策"),
    BenchCase(id: 48, category: "compound", pinyin: "rengongzhinengjishuzhengzaigaibianshijie", expected: "人工智能技术正在改变世界"),
    BenchCase(id: 49, category: "compound", pinyin: "shanghaihongqiaohuochezhandaojichanghenfangbian", expected: "上海虹桥火车站到机场很方便"),
    BenchCase(id: 50, category: "compound", pinyin: "xinnengyuanqicheshichangzengzhangxunsu", expected: "新能源汽车市场增长迅速"),
    BenchCase(id: 51, category: "compound", pinyin: "shuzihuazhuanxingtishengleqiyeyunyingxiaolv", expected: "数字化转型提升了企业运营效率"),
    BenchCase(id: 52, category: "compound", pinyin: "diannaojianpanheshubiaodouxuyaodingqiqingli", expected: "电脑键盘和鼠标都需要定期清理"),
    BenchCase(id: 53, category: "compound", pinyin: "wuliupeisongsudukuaiyijingqianshouwancheng", expected: "物流配送速度快已经签收完成"),
    BenchCase(id: 54, category: "compound", pinyin: "changshijiankandiannaozhuyibaohushili", expected: "长时间看电脑注意保护视力"),
    BenchCase(id: 55, category: "compound", pinyin: "xinwenfabuhuishangjieshaolezuixinjinzhan", expected: "新闻发布会上介绍了最新进展"),
    BenchCase(id: 56, category: "compound", pinyin: "gongsiwenhuagulijishuchuangxinyutuanduihezuo", expected: "公司文化鼓励技术创新与团队合作"),
    BenchCase(id: 57, category: "compound", pinyin: "xiandaishehuizhongxinxichuanbosudufeichangkuai", expected: "现代社会中信息传播速度非常快"),
    BenchCase(id: 58, category: "compound", pinyin: "dianshangpingtaizaijieriqijiantuichudaliangyouhui", expected: "电商平台在节日期间推出大量优惠"),
    BenchCase(id: 59, category: "compound", pinyin: "chengshigonggongjiaotongxitongyuelaiyuebianjie", expected: "城市公共交通系统越来越便捷"),
    BenchCase(id: 60, category: "compound", pinyin: "womenjihuazaixiageyuewanchengsuoyoukaifarenwu", expected: "我们计划在下个月完成所有开发任务"),
]

private func editDistance(_ a: String, _ b: String) -> Int {
    let sa = Array(a.unicodeScalars)
    let sb = Array(b.unicodeScalars)
    if sa.isEmpty { return sb.count }
    if sb.isEmpty { return sa.count }
    var prev = Array(0...sb.count)
    var curr = [Int](repeating: 0, count: sb.count + 1)
    for i in 1...sa.count {
        curr[0] = i
        let ca = sa[i - 1]
        for j in 1...sb.count {
            let cost = ca == sb[j - 1] ? 0 : 1
            let del = prev[j] + 1
            let ins = curr[j - 1] + 1
            let sub = prev[j - 1] + cost
            curr[j] = min(del, min(ins, sub))
        }
        swap(&prev, &curr)
    }
    return prev[sb.count]
}

private func charHits(expected: String, got: String) -> (hits: Int, total: Int) {
    let total = expected.unicodeScalars.count
    let dist = editDistance(expected, got)
    return (max(0, total - dist), total)
}

private func percentile(_ sorted: [Double], _ p: Double) -> Double {
    guard !sorted.isEmpty else { return 0.0 }
    let idx = min(sorted.count - 1, max(0, Int(ceil(p * Double(sorted.count))) - 1))
    return sorted[idx]
}

private func jsonEscape(_ s: String) -> String {
    var out = "\""
    for scalar in s.unicodeScalars {
        switch scalar.value {
        case 0x22: out += "\\\""
        case 0x5C: out += "\\\\"
        case 0x08: out += "\\b"
        case 0x0C: out += "\\f"
        case 0x0A: out += "\\n"
        case 0x0D: out += "\\r"
        case 0x09: out += "\\t"
        case 0x00..<0x20: out += String(format: "\\u%04x", scalar.value)
        default: out.unicodeScalars.append(scalar)
        }
    }
    out += "\""
    return out
}

private func evaluate(
    decoder: PinyinDecoder,
    corpus: [BenchCase],
    warmupRounds: Int,
    benchRounds: Int
) throws -> ModeStats {
    // Precompute keystroke prefixes for each sentence (outside timed loops).
    let prefixSteps: [[String]] = corpus.map { item in
        let bytes = Array(item.pinyin.utf8)
        return (1...bytes.count).map { String(decoding: bytes[0..<$0], as: UTF8.self) }
    }

    for _ in 0..<warmupRounds {
        for (idx, item) in corpus.enumerated() {
            decoder.clearCache()
            for step in prefixSteps[idx] {
                _ = try decoder.decode(step, previous: "", generation: 0, limit: 32)
            }
            decoder.clearCache()
            _ = try decoder.decode(item.pinyin, previous: "", generation: 0, limit: 32)
        }
    }

    // 1. Incremental keystroke-by-keystroke typing latency (real interactive IME path).
    var outputs = [String](repeating: "", count: corpus.count)
    var incSamplesMs = [Double]()
    let totalKeystrokesPerRound = prefixSteps.reduce(0) { $0 + $1.count }
    incSamplesMs.reserveCapacity(totalKeystrokesPerRound * benchRounds)

    for round in 0..<benchRounds {
        for (idx, steps) in prefixSteps.enumerated() {
            decoder.clearCache()
            var lastTop = ""
            for step in steps {
                let t0 = DispatchTime.now().uptimeNanoseconds
                let cands = try decoder.decode(step, previous: "", generation: round, limit: 32)
                let t1 = DispatchTime.now().uptimeNanoseconds
                incSamplesMs.append(Double(t1 - t0) / 1_000_000.0)
                lastTop = cands.first?.text ?? ""
            }
            if round == 0 {
                outputs[idx] = lastTop
            }
        }
    }

    // 2. Cold full-sentence decode latency (cache cleared before entire sentence).
    var coldSamplesMs = [Double]()
    coldSamplesMs.reserveCapacity(corpus.count * benchRounds)

    for round in 0..<benchRounds {
        for (idx, item) in corpus.enumerated() {
            decoder.clearCache()
            let t0 = DispatchTime.now().uptimeNanoseconds
            let cands = try decoder.decode(item.pinyin, previous: "", generation: round, limit: 32)
            let t1 = DispatchTime.now().uptimeNanoseconds
            coldSamplesMs.append(Double(t1 - t0) / 1_000_000.0)
            if round == 0 {
                let coldTop = cands.first?.text ?? ""
                precondition(coldTop == outputs[idx],
                             "Incremental vs cold Top-1 mismatch on \(item.pinyin): inc=\(outputs[idx]) cold=\(coldTop)")
            }
        }
    }

    var exactHits = 0
    var totalCharHits = 0
    var totalChars = 0
    for (idx, item) in corpus.enumerated() {
        let got = outputs[idx]
        if got == item.expected { exactHits += 1 }
        let ch = charHits(expected: item.expected, got: got)
        totalCharHits += ch.hits
        totalChars += ch.total
    }

    let sortedInc = incSamplesMs.sorted()
    let incAvgMs = incSamplesMs.isEmpty ? 0.0 : incSamplesMs.reduce(0.0, +) / Double(incSamplesMs.count)
    let sortedCold = coldSamplesMs.sorted()
    let coldAvgMs = coldSamplesMs.isEmpty ? 0.0 : coldSamplesMs.reduce(0.0, +) / Double(coldSamplesMs.count)
    return ModeStats(
        exactHits: exactHits,
        exactTotal: corpus.count,
        charHits: totalCharHits,
        charTotal: totalChars,
        incSamples: incSamplesMs.count,
        incAvgMs: incAvgMs,
        incP50Ms: percentile(sortedInc, 0.50),
        incP95Ms: percentile(sortedInc, 0.95),
        incMaxMs: sortedInc.last ?? 0.0,
        coldAvgMs: coldAvgMs,
        coldP50Ms: percentile(sortedCold, 0.50),
        coldP95Ms: percentile(sortedCold, 0.95),
        coldMaxMs: sortedCold.last ?? 0.0,
        outputs: outputs
    )
}

private func buildCategoryStats(
    corpus: [BenchCase],
    baseOutputs: [String],
    lmOutputs: [String]
) -> [CategoryStats] {
    let order = ["daily", "tech", "homophone", "compound"]
    return order.map { cat in
        var count = 0
        var baseExact = 0
        var lmExact = 0
        var baseChar = 0
        var lmChar = 0
        var charTotal = 0
        for (idx, item) in corpus.enumerated() where item.category == cat {
            count += 1
            if baseOutputs[idx] == item.expected { baseExact += 1 }
            if lmOutputs[idx] == item.expected { lmExact += 1 }
            let bc = charHits(expected: item.expected, got: baseOutputs[idx])
            let lc = charHits(expected: item.expected, got: lmOutputs[idx])
            baseChar += bc.hits
            lmChar += lc.hits
            charTotal += bc.total
        }
        return CategoryStats(
            category: cat,
            count: count,
            baseExact: baseExact,
            lmExact: lmExact,
            baseCharHits: baseChar,
            lmCharHits: lmChar,
            charTotal: charTotal
        )
    }
}

private func encodeModeJSON(_ m: ModeStats) -> String {
    let exactPct = m.exactTotal > 0 ? (Double(m.exactHits) * 100.0 / Double(m.exactTotal)) : 0.0
    let charPct = m.charTotal > 0 ? (Double(m.charHits) * 100.0 / Double(m.charTotal)) : 0.0
    let outs = m.outputs.map(jsonEscape).joined(separator: ",")
    return """
    {"exact_hits":\(m.exactHits),"exact_total":\(m.exactTotal),"exact_pct":\(String(format: "%.2f", exactPct)),"char_hits":\(m.charHits),"char_total":\(m.charTotal),"char_pct":\(String(format: "%.2f", charPct)),"inc_samples":\(m.incSamples),"inc_avg_ms":\(String(format: "%.4f", m.incAvgMs)),"inc_p50_ms":\(String(format: "%.4f", m.incP50Ms)),"inc_p95_ms":\(String(format: "%.4f", m.incP95Ms)),"inc_max_ms":\(String(format: "%.4f", m.incMaxMs)),"cold_avg_ms":\(String(format: "%.4f", m.coldAvgMs)),"cold_p50_ms":\(String(format: "%.4f", m.coldP50Ms)),"cold_p95_ms":\(String(format: "%.4f", m.coldP95Ms)),"cold_max_ms":\(String(format: "%.4f", m.coldMaxMs)),"outputs":[\(outs)]}
    """
}

private func buildJSONReport(
    distDir: String,
    base: MPYFile,
    lm: LanguageModelPack,
    warmupRounds: Int,
    benchRounds: Int,
    baseStats: ModeStats,
    lmStats: ModeStats,
    categories: [CategoryStats]
) -> String {
    let corpusJSON = benchmarkCorpus.map { c in
        "{\"id\":\(c.id),\"category\":\(jsonEscape(c.category)),\"pinyin\":\(jsonEscape(c.pinyin)),\"expected\":\(jsonEscape(c.expected))}"
    }.joined(separator: ",")
    let catJSON = categories.map { c in
        "{\"category\":\(jsonEscape(c.category)),\"count\":\(c.count),\"base_exact\":\(c.baseExact),\"lm_exact\":\(c.lmExact),\"base_char_hits\":\(c.baseCharHits),\"lm_char_hits\":\(c.lmCharHits),\"char_total\":\(c.charTotal)}"
    }.joined(separator: ",")

    return """
    {
      "engine": "swift",
      "dist": \(jsonEscape(distDir)),
      "pack_info": {
        "base_bytes": \(base.byteSize),
        "base_words": \(base.words),
        "lm_bytes": \(lm.byteSize),
        "lm_unigrams": \(lm.unigramCount),
        "lm_bigrams": \(lm.bigramCount),
        "lm_trigrams": \(lm.trigramCount)
      },
      "corpus_size": \(benchmarkCorpus.count),
      "warmup_rounds": \(warmupRounds),
      "bench_rounds": \(benchRounds),
      "corpus": [\(corpusJSON)],
      "base_only": \(encodeModeJSON(baseStats)),
      "base_plus_lm": \(encodeModeJSON(lmStats)),
      "by_category": [\(catJSON)]
    }
    """
}

@main
struct LMBenchmark {
    static func main() throws {
        var distDir = NSHomeDirectory() + "/Library/Application Support/Mypeless/ime/full"
        var warmupRounds = 2
        var benchRounds = 3
        var jsonOutPath: String?
        var maxP95Ms: Double = 0.0
        var verbose = false

        var i = 1
        let args = CommandLine.arguments
        while i < args.count {
            switch args[i] {
            case "--dist":
                i += 1
                guard i < args.count else {
                    fputs("Error: --dist requires a directory path\n", stderr)
                    exit(2)
                }
                distDir = args[i]
            case "--warmup":
                i += 1
                guard i < args.count, let v = Int(args[i]), v >= 0 else {
                    fputs("Error: --warmup requires a non-negative integer\n", stderr)
                    exit(2)
                }
                warmupRounds = v
            case "--rounds":
                i += 1
                guard i < args.count, let v = Int(args[i]), v >= 1 else {
                    fputs("Error: --rounds requires a positive integer\n", stderr)
                    exit(2)
                }
                benchRounds = v
            case "--json":
                i += 1
                guard i < args.count else {
                    fputs("Error: --json requires a file path\n", stderr)
                    exit(2)
                }
                jsonOutPath = args[i]
            case "--max-p95-ms":
                i += 1
                guard i < args.count, let v = Double(args[i]), v >= 0 else {
                    fputs("Error: --max-p95-ms requires a non-negative number\n", stderr)
                    exit(2)
                }
                maxP95Ms = v
            case "--verbose":
                verbose = true
            case "--help", "-h":
                print("Usage: LMBenchmark [--dist <dir>] [--warmup <N>] [--rounds <N>] [--json <path>] [--max-p95-ms <ms>] [--verbose]")
                exit(0)
            default:
                fputs("Unknown argument: \(args[i])\n", stderr)
                exit(2)
            }
            i += 1
        }

        for item in benchmarkCorpus {
            precondition(item.pinyin.utf8.count <= 64, "Pinyin exceeds 64-byte decoder limit: \(item.pinyin)")
        }

        let baseURL = URL(fileURLWithPath: distDir).appendingPathComponent("base-zh.pack")
        let lmURL = URL(fileURLWithPath: distDir).appendingPathComponent("lm-zh.pack")
        guard FileManager.default.fileExists(atPath: baseURL.path) else {
            fputs("Error: base-zh.pack not found at \(baseURL.path)\n", stderr)
            exit(1)
        }
        guard FileManager.default.fileExists(atPath: lmURL.path) else {
            fputs("Error: lm-zh.pack not found at \(lmURL.path)\n", stderr)
            exit(1)
        }

        let basePack = try MPYFile(url: baseURL, personal: false, bundled: true)
        let lmPack = try LanguageModelPack(url: lmURL, verifyFull: false)

        let baseDecoder = PinyinDecoder(base: basePack, personal: nil)
        let lmDecoder = PinyinDecoder(base: basePack, personal: nil, lm: lmPack)

        let baseStats = try evaluate(decoder: baseDecoder, corpus: benchmarkCorpus, warmupRounds: warmupRounds, benchRounds: benchRounds)
        let lmStats = try evaluate(decoder: lmDecoder, corpus: benchmarkCorpus, warmupRounds: warmupRounds, benchRounds: benchRounds)
        let categories = buildCategoryStats(corpus: benchmarkCorpus, baseOutputs: baseStats.outputs, lmOutputs: lmStats.outputs)

        let baseExactPct = Double(baseStats.exactHits) * 100.0 / Double(baseStats.exactTotal)
        let baseCharPct = Double(baseStats.charHits) * 100.0 / Double(baseStats.charTotal)
        let lmExactPct = Double(lmStats.exactHits) * 100.0 / Double(lmStats.exactTotal)
        let lmCharPct = Double(lmStats.charHits) * 100.0 / Double(lmStats.charTotal)

        print(String(format: "[Swift] Pack dir: %@ (base-zh=%d words / %.1f MiB, lm-zh=%u uni / %u bi / %u tri / %.1f MiB)",
                     distDir, basePack.words, Double(basePack.byteSize) / 1048576.0,
                     lmPack.unigramCount, lmPack.bigramCount, lmPack.trigramCount,
                     Double(lmPack.byteSize) / 1048576.0))
        print(String(format: "[Swift] Corpus: %d sentences (%d chars), warmup=%d, rounds=%d (%d keystroke / %d cold samples)",
                     benchmarkCorpus.count, baseStats.charTotal, warmupRounds, benchRounds, baseStats.incSamples, benchmarkCorpus.count * benchRounds))
        print(String(format: "  base-zh only       | Exact: %2d/%2d (%5.1f%%) | Char: %3d/%3d (%5.1f%%) | key p50/p95/max: %.3f/%.3f/%.3f ms | cold p50/p95: %.3f/%.3f ms",
                     baseStats.exactHits, baseStats.exactTotal, baseExactPct,
                     baseStats.charHits, baseStats.charTotal, baseCharPct,
                     baseStats.incP50Ms, baseStats.incP95Ms, baseStats.incMaxMs,
                     baseStats.coldP50Ms, baseStats.coldP95Ms))
        print(String(format: "  base-zh + lm-zh    | Exact: %2d/%2d (%5.1f%%) | Char: %3d/%3d (%5.1f%%) | key p50/p95/max: %.3f/%.3f/%.3f ms | cold p50/p95: %.3f/%.3f ms",
                     lmStats.exactHits, lmStats.exactTotal, lmExactPct,
                     lmStats.charHits, lmStats.charTotal, lmCharPct,
                     lmStats.incP50Ms, lmStats.incP95Ms, lmStats.incMaxMs,
                     lmStats.coldP50Ms, lmStats.coldP95Ms))

        if verbose {
            print("\n[Swift] Per-sentence results:")
            for (idx, item) in benchmarkCorpus.enumerated() {
                let bOut = baseStats.outputs[idx]
                let lOut = lmStats.outputs[idx]
                let bMark = bOut == item.expected ? "OK" : "XX"
                let lMark = lOut == item.expected ? "OK" : "XX"
                print(String(format: "  #%02d [%-9s] %-48s | exp=%@ | base[%@]=%@ | lm[%@]=%@",
                             item.id, (item.category as NSString).utf8String!, (item.pinyin as NSString).utf8String!,
                             item.expected, bMark, bOut, lMark, lOut))
            }
        }

        if let jsonOutPath {
            let json = buildJSONReport(
                distDir: distDir,
                base: basePack,
                lm: lmPack,
                warmupRounds: warmupRounds,
                benchRounds: benchRounds,
                baseStats: baseStats,
                lmStats: lmStats,
                categories: categories
            )
            try json.write(toFile: jsonOutPath, atomically: true, encoding: .utf8)
        }

        if maxP95Ms > 0.0 && lmStats.incP95Ms > maxP95Ms {
            fputs(String(format: "FAIL [Swift]: base-zh + lm-zh incremental keystroke p95 %.3f ms exceeds budget %.3f ms\n", lmStats.incP95Ms, maxP95Ms), stderr)
            exit(1)
        }
    }
}
