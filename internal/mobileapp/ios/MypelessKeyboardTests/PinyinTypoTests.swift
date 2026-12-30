// Standalone Swift test suite for PinyinDecoder typo tolerance, fuzzy initials,
// low-conflict ranking gates, incremental prefix cache, and latency benchmarks.
//
// Compile & run from internal/mobileapp/ios:
//   swiftc -O -swift-version 5 -warnings-as-errors \
//     MPYFile.swift AssocPack.swift MypelessKeyboard/PinyinPack.swift \
//     MypelessKeyboard/PinyinDecoder.swift MypelessKeyboard/KeyboardLayoutSpec.swift \
//     MypelessKeyboardTests/PinyinTypoTests.swift -o /tmp/pinyin-typo-tests \
//     && /tmp/pinyin-typo-tests

import Foundation
import CryptoKit

private extension Data {
    mutating func putLE(_ value: Int, _ at: Int, _ width: Int = 4) {
        for byte in 0..<width {
            self[at + byte] = UInt8(truncatingIfNeeded: value >> (8 * byte))
        }
    }
    mutating func sealMPY1() {
        replaceSubrange(64..<96, with: Data(count: 32))
        replaceSubrange(64..<96, with: Data(SHA256.hash(data: self)))
    }
}

private typealias TypoRow = (text: String, full: String, short: String, freq: Int)

private func buildMPY1(_ input: [TypoRow], personal: Bool = false, rev: Int = 1) -> Data {
    let rows = input.sorted { ($0.text, $0.full) < ($1.text, $1.full) }
    var wordFreq = [String: Int]()
    for r in rows where wordFreq[r.text] == nil { wordFreq[r.text] = r.freq }
    let words = Array(wordFreq.keys).sorted { $0.utf8.lexicographicallyPrecedes($1.utf8) }
    var wordIndex = [String: Int](minimumCapacity: words.count)
    for (i, w) in words.enumerated() { wordIndex[w] = i }

    let reading = 96 + words.count * 24
    let index = reading + 16 * rows.count
    let pool = index + 16 * rows.count
    var data = Data(count: pool)
    data.replaceSubrange(0..<4, with: "MPY1".utf8)
    data.putLE(1, 4, 2)
    data[6] = personal ? 1 : 0
    data[7] = 96
    data.putLE(1, 8)
    data.putLE(rev, 16, 8)
    data.putLE(words.count, 24)
    data.putLE(rows.count, 28)
    data.putLE(0, 32)

    for (i, text) in words.enumerated() {
        let at = 96 + 24 * i
        data.putLE(data.count - pool, at)
        data.putLE(text.utf8.count, at + 4, 2)
        data.putLE(personal ? 1 : 0, at + 6, 2)
        data.putLE(wordFreq[text]!, at + 8)
        data.putLE(0, at + 12)
        data.putLE(0, at + 16, 2)
        data.putLE(personal ? 768 : 0, at + 18, 2)
        data.append(contentsOf: text.utf8)
    }
    for (i, item) in rows.enumerated() {
        let at = reading + i * 16
        data.putLE(wordIndex[item.text]!, at)
        data.putLE(data.count - pool, at + 4)
        data.append(contentsOf: item.full.utf8)
        data.putLE(data.count - pool, at + 8)
        data.append(contentsOf: item.short.utf8)
        data[at + 12] = UInt8(item.full.utf8.count)
        data[at + 13] = UInt8(item.short.utf8.count)
    }
    for (offset, short) in [(index, false), (index + 8 * rows.count, true)] {
        let order = rows.indices.sorted {
            let l = short ? rows[$0].short : rows[$0].full
            let r = short ? rows[$1].short : rows[$1].full
            return (l, $0) < (r, $1)
        }
        for start in stride(from: 0, to: order.count, by: 256) {
            let block = order[start..<min(order.count, start + 256)]
            let best = block.max { (rows[$0].freq, -$0) < (rows[$1].freq, -$1) }!
            for i in block.indices {
                data.putLE(order[i], offset + i * 8)
                data.putLE(best, offset + i * 8 + 4)
            }
        }
    }
    data.putLE(data.count, 12)
    data.putLE(data.count - pool, 36)
    data.sealMPY1()
    return data
}

private func assertTrue(_ ok: Bool, _ msg: String, line: Int = #line) {
    if !ok {
        fputs("FAIL line \(line): \(msg)\n", stderr)
        exit(1)
    }
}

@main
struct PinyinTypoTests {
    static func runSuite(decoder: PinyinDecoder, label: String, hasExtendedFH: Bool, fileBacked: Bool = false) throws {
        // 1. Typo & fuzzy recall checks
        let mustContain: [(query: String, want: String, maxIdx: Int)] = [
            ("buhaoyisu", "不好意思", 0),
            ("shnme", "什么", 0),
            ("sheme", "什么", 0),
            ("wanshag", "晚上", 0),
            ("jintiant", "今天", 0),
            ("nihaob", "你好", 1),
            ("nihaoi", "你好", 0),
            ("womrn", "我们", 0),
            ("shenmr", "什么", 0),
            ("zhidso", "知道", 0),
            ("nihoa", "你好", 0),
            ("xieixe", "谢谢", 0),
            ("wmoen", "我们", 0),
            ("zhedne", "真的", 0),
            ("nnihao", "你好", 0),
            ("hso", "好", 0),
            ("luli", "努力", 3),
            ("sihou", "时候", 2),
            ("shenm", "什么", 1)
        ]

        print("[\(label)] Recall & ranking verification:")
        for (query, want, maxIdx) in mustContain {
            let cands = try decoder.decode(query, generation: 1, limit: 16)
            let idx = cands.firstIndex { $0.text == want }
            let preview = cands.prefix(5).map { "\($0.text)(\($0.consumed))" }.joined(separator: ", ")
            let idxStr = idx.map { "\($0)" } ?? "MISS"
            print("  \(query.padding(toLength: 10, withPad: " ", startingAt: 0)) -> want \(want) got idx=\(idxStr) [\(preview)]")
            assertTrue(idx != nil && idx! <= maxIdx, "\(label) '\(query)' expected '\(want)' at idx <= \(maxIdx), got [\(preview)]")
        }

        // 2. Exact-match #1 preservation regressions
        for (query, wantFirst) in [
            ("nihao", "你好"),
            ("women", "我们"),
            ("zhongguo", "中国"),
            ("luli", "炉里")
        ] {
            let cands = try decoder.decode(query, generation: 2, limit: 16)
            let first = cands.first?.text ?? ""
            assertTrue(first == wantFirst, "\(label) exact '\(query)' expected #1='\(wantFirst)', got '\(first)'")
        }
        let luliTop = try decoder.decode("luli", generation: 3, limit: 16).map { $0.text }
        assertTrue(luliTop.prefix(2).contains("炉里") && luliTop.prefix(2).contains("陆离"),
                   "\(label) 'luli' expected 炉里/陆离 in top 2, got \(Array(luliTop.prefix(5)))")

        // 3. Long input (>12 chars) QWERTY neighbor tolerance
        if hasExtendedFH {
            let fayan = try decoder.decode("hayan", generation: 4, limit: 16).map { $0.text }
            assertTrue(fayan.contains("发言") || fayan.contains("发扬"),
                       "\(label) 'hayan' f<->h fuzzy expected 发言/发扬, got \(Array(fayan.prefix(6)))")
        } else {
            let longTypo = try decoder.decode("jintiantianqizhenhso", generation: 4, limit: 16)
            assertTrue(longTypo.first?.text == "今天天气真好",
                       "\(label) long typo 'jintiantianqizhenhso' expected 今天天气真好, got \(longTypo.prefix(3).map(\.text))")
            let fayan = try decoder.decode("hayan", generation: 5, limit: 16).map { $0.text }
            assertTrue(fayan.contains("发言"),
                       "\(label) 'hayan' f<->h fuzzy expected 发言, got \(Array(fayan.prefix(6)))")
        }

        // 4. Incremental single-session prefix cache equivalence & generation restamping
        let fresh = PinyinDecoder(base: decoder.base, personal: decoder.personal)
        let steps = ["z", "zh", "zho", "zhon", "zhong", "zhongg", "zhonggu", "zhongguo"]
        var cachedOut = [PinyinCandidate]()
        for (i, s) in steps.enumerated() {
            let gen = 100 + i
            cachedOut = try decoder.decode(s, generation: gen, limit: 16)
            let exp = try fresh.decode(s, generation: gen, limit: 16)
            let gotPairs = cachedOut.map { "\($0.text):\($0.consumed):\($0.generation)" }
            let expPairs = exp.map { "\($0.text):\($0.consumed):\($0.generation)" }
            assertTrue(gotPairs == expPairs, "\(label) prefix cache mismatch at '\(s)': got \(gotPairs.prefix(5)) vs \(expPairs.prefix(5))")
        }
        // Exact repeat with new generation must restamp generation
        let repeated = try decoder.decode("zhongguo", generation: 999, limit: 16)
        assertTrue(repeated.first?.text == "中国" && repeated.allSatisfy { $0.generation == 999 },
                   "\(label) exact cache hit must restamp generation")
        // Empty clears cache safely; non-prefix replaces cache cleanly
        let cleared = try decoder.decode("", generation: 1000, limit: 16)
        assertTrue(cleared.isEmpty, "\(label) empty decode must return empty")
        let switched = try decoder.decode("nihao", generation: 1001, limit: 16)
        assertTrue(switched.first?.text == "你好", "\(label) non-prefix decode after clear must succeed")

        // 5. Thread-safety smoke test under concurrent reads (skip file-backed MPYFile whose LRU page cache is serial-only)
        if !fileBacked {
            let group = DispatchGroup()
            let queue = DispatchQueue.global(qos: .userInitiated)
            let lock = NSLock()
            var threadError: String?
            let queries = ["buhaoyisu", "shnme", "wanshag", "jintiant", "luli", "nihao", "women", "zhongguo"]
            for i in 0..<24 {
                group.enter()
                queue.async {
                    defer { group.leave() }
                    do {
                        let q = queries[i % queries.count]
                        let out = try decoder.decode(q, generation: 2000 + i, limit: 16)
                        if out.isEmpty {
                            lock.lock(); threadError = "empty result for \(q)"; lock.unlock()
                        }
                    } catch {
                        lock.lock(); threadError = "error: \(error)"; lock.unlock()
                    }
                }
            }
            group.wait()
            assertTrue(threadError == nil, "\(label) concurrent decode failed: \(threadError ?? "")")
        }

        // 6. Real latency benchmark (avg ms across all key typo + regression queries)
        let benchQueries = [
            "buhaoyisu", "shnme", "sheme", "wanshag", "jintiant",
            "womrn", "shenmr", "zhidso", "nihoa", "xieixe",
            "wmoen", "zhedne", "nnihao", "luli", "hso",
            "nihao", "women", "zhongguo"
        ]
        // Warm up caches/mmap pages once
        for q in benchQueries { _ = try decoder.decode(q, generation: 0, limit: 16) }
        let rounds = 5
        var perQueryAvg = [String: Double]()
        var totalMs = 0.0
        for q in benchQueries {
            var qMs = 0.0
            for r in 0..<rounds {
                // Alternate a dummy query to defeat exact-hit cache and measure real decode time
                _ = try decoder.decode("a", generation: 0, limit: 16)
                let t0 = CFAbsoluteTimeGetCurrent()
                _ = try decoder.decode(q, generation: r, limit: 16)
                qMs += (CFAbsoluteTimeGetCurrent() - t0) * 1000.0
            }
            let avg = qMs / Double(rounds)
            perQueryAvg[q] = avg
            totalMs += avg
        }
        let overallAvg = totalMs / Double(benchQueries.count)
        print("[\(label)] Cold-cache decode avg: \(String(format: "%.3f", overallAvg)) ms across \(benchQueries.count) queries (\(rounds) rounds each):")
        for q in benchQueries {
            print("  \(q.padding(toLength: 10, withPad: " ", startingAt: 0)) \(String(format: "%6.3f", perQueryAvg[q]!)) ms")
        }
        // Incremental typing benchmark (realistic continuous keystrokes)
        var incTotal = 0.0
        let incRounds = 10
        for r in 0..<incRounds {
            _ = try decoder.decode("", generation: 0, limit: 16)
            let t0 = CFAbsoluteTimeGetCurrent()
            for s in steps {
                _ = try decoder.decode(s, generation: r, limit: 16)
            }
            incTotal += (CFAbsoluteTimeGetCurrent() - t0) * 1000.0 / Double(steps.count)
        }
        let incAvg = incTotal / Double(incRounds)
        print("[\(label)] Incremental typing avg (z..zhongguo): \(String(format: "%.3f", incAvg)) ms/keystroke")
    }

    static func main() throws {
        // Offline synthetic fixture (CI-safe)
        let rows: [TypoRow] = [
            ("不好意思", "buhaoyisi", "bhys", 150_000),
            ("不好", "buhao", "bh", 50_000),
            ("艺术", "yishu", "ys", 30_000),
            ("什么", "shenme", "sm", 400_000),
            ("晚上", "wanshang", "ws", 98_266),
            ("今天", "jintian", "jt", 260_000),
            ("今天听", "jintianting", "jtt", 972),
            ("天气", "tianqi", "tq", 70_000),
            ("真好", "zhenhao", "zh", 50_000),
            ("我们", "women", "wm", 1_500_000),
            ("知道", "zhidao", "zd", 300_000),
            ("你好", "nihao", "nh", 500_000),
            ("你好不", "nihaobu", "nhb", 958),
            ("谢谢", "xiexie", "xx", 200_000),
            ("真的", "zhende", "zd", 481_893),
            ("中国", "zhongguo", "zg", 438_875),
            ("炉里", "luli", "ll", 874),
            ("陆离", "luli", "ll", 828),
            ("努力", "nuli", "nl", 143_407),
            ("死后", "sihou", "sh", 18_000),
            ("时候", "shihou", "sh", 250_000),
            ("好", "hao", "h", 6_427_295),
            ("神", "shen", "s", 20_000),
            ("发言", "fayan", "fy", 120_000),
            ("设", "she", "s", 12_362),
            ("么", "me", "m", 117_392),
            ("他", "ta", "t", 1_433_774),
            ("吧", "ba", "b", 1_600_248),
            ("哦", "o", "o", 171_909),
            ("还是", "haishi", "hs", 1_251_990),
            ("速", "su", "s", 9_119),
            ("一", "yi", "y", 500_000),
            ("不", "bu", "b", 500_000),
            ("啊", "a", "a", 100_000)
        ]
        let base = try MPYFile(data: buildMPY1(rows), personal: false)
        try runSuite(decoder: PinyinDecoder(base: base, personal: nil), label: "fixture", hasExtendedFH: false)
        print("Fixture tests passed!")

        // Optional real local base-zh.pack verification
        let packPath: String
        if CommandLine.arguments.count >= 2 {
            packPath = CommandLine.arguments[1]
        } else {
            packPath = NSHomeDirectory() + "/Library/Caches/mypeless/ime/v2/base-zh.pack"
        }
        if FileManager.default.fileExists(atPath: packPath) {
            let realBase = try MPYFile(url: URL(fileURLWithPath: packPath), personal: false)
            try runSuite(decoder: PinyinDecoder(base: realBase, personal: nil), label: "base-zh.pack", hasExtendedFH: true, fileBacked: true)
            print("Real base-zh.pack tests passed!")
        } else {
            print("SKIP real base-zh.pack (not found at \(packPath))")
        }
    }
}
