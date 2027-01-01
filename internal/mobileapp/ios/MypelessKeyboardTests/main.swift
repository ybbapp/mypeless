// From internal/mobileapp/ios on macOS:
// swiftc -O -swift-version 5 -warnings-as-errors MPYFile.swift AssocPack.swift LanguageModelPack.swift IMEPackStore.swift UserLexiconStore.swift SyncedClipboardStore.swift ReturnAppSchemes.swift MypelessKeyboard/Pinyin*.swift MypelessKeyboard/SharedPinyinWorker.swift MypelessKeyboard/AIPredictController.swift MypelessKeyboard/InputFieldProfile.swift MypelessKeyboard/ClipboardLinkExtractor.swift MypelessKeyboard/SupplementaryLexicon.swift MypelessKeyboard/KeyboardLayoutSpec.swift MypelessKeyboardTests/main.swift -o /tmp/mpy-tests && /tmp/mpy-tests
import Foundation
import CryptoKit

extension Data {
    mutating func put(_ value: Int, _ at: Int, _ width: Int = 4) {
        for byte in 0..<width { self[at + byte] = UInt8(truncatingIfNeeded: value >> (8 * byte)) }
    }
    mutating func seal() {
        replaceSubrange(64..<96, with: Data(count: 32))
        replaceSubrange(64..<96, with: Data(SHA256.hash(data: self)))
    }
}

typealias Row = (text: String, full: String, short: String, freq: Int)
func pack(_ input: [Row], personal: Bool = false, rev: Int = 1) -> Data {
    let rows = input.sorted { ($0.text, $0.full) < ($1.text, $1.full) }
    var wordFreq = [String: Int]()
    for r in rows where wordFreq[r.text] == nil { wordFreq[r.text] = r.freq }
    let words = Array(wordFreq.keys).sorted()
    var wordIndex = [String: Int](minimumCapacity: words.count)
    for (i, w) in words.enumerated() { wordIndex[w] = i }
    let hasEdge = wordIndex["北京"] != nil && wordIndex["大学"] != nil && !personal
    let reading = 96 + words.count * 24
    let index = reading + 16 * rows.count
    let edge = index + 16 * rows.count
    let pool = edge + (hasEdge ? 8 : 0)
    var data = Data(count: pool)
    data.replaceSubrange(0..<4, with: "MPY1".utf8)
    data.put(1, 4, 2)
    data[6] = personal ? 1 : 0
    data[7] = 96
    data.put(1, 8)
    data.put(rev, 16, 8)
    data.put(words.count, 24)
    data.put(rows.count, 28)
    data.put(hasEdge ? 1 : 0, 32)
    var count = 0
    for (i, text) in words.enumerated() {
        let at = 96 + 24 * i
        data.put(data.count - pool, at)
        data.put(text.utf8.count, at + 4, 2)
        data.put(personal ? 1 : 0, at + 6, 2)
        data.put(wordFreq[text]!, at + 8)
        data.put(count, at + 12)
        if hasEdge && text == "北京" {
            count = 1
            data.put(1, at + 16, 2)
            data.put(wordIndex["大学"]!, edge)
            data.put(1024, edge + 4, 2)
        }
        data.put(personal ? 768 : 0, at + 18, 2)
        data.append(contentsOf: text.utf8)
    }
    for (i, item) in rows.enumerated() {
        let at = reading + i * 16
        data.put(wordIndex[item.text]!, at)
        data.put(data.count - pool, at + 4)
        data.append(contentsOf: item.full.utf8)
        data.put(data.count - pool, at + 8)
        data.append(contentsOf: item.short.utf8)
        data[at + 12] = UInt8(item.full.count)
        data[at + 13] = UInt8(item.short.count)
    }
    for short in [false, true] {
        func key(_ i: Int) -> String { short ? rows[i].short : rows[i].full }
        let ids = rows.indices.sorted { (key($0), $0) < (key($1), $1) }
        for start in stride(from: 0, to: ids.count, by: 256) {
            let block = ids[start..<min(ids.count, start + 256)]
            let best = block.max { (rows[$0].freq, -$0) < (rows[$1].freq, -$1) }!
            for i in block.indices {
                let at = index + (short ? rows.count * 8 : 0) + i * 8
                data.put(ids[i], at)
                data.put(best, at + 4)
            }
        }
    }
    data.put(data.count, 12)
    data.put(data.count - pool, 36)
    data.seal()
    return data
}

func check(_ condition: @autoclosure () throws -> Bool, line: UInt = #line) rethrows {
    let ok = try condition()
    precondition(ok, "Failed line \(line)")
}

// MARK: - 1. Baseline MPY1, Decoder & Session Tests

let rows: [Row] = [("你","ni","n",100), ("好","hao","h",100), ("你好","nihao","nh",200),
    ("北","bei","b",30), ("京","jing","j",20), ("北京","beijing","bj",100), ("大学","daxue","dx",100),
    ("北京大学","beijingdaxue","bjdx",1000), ("Go语言","goyuyan","gyy",100),
    ("重庆","chongqing","cq",50), ("重","zhong","z",20), ("重","chong","c",20),
    ("用","yong","y",200), ("模型","moxing","mx",300)]
let data = pack(rows)
let base = try MPYFile(data: data, personal: false)
let decoder = PinyinDecoder(base: base, personal: nil)
for (key, text) in [("nihao","你好"), ("nh","你好"), ("beij","北京"), ("bjdx","北京大学"),
                    ("bei'jing","北京"), ("gyy","Go语言"), ("cq","重庆"), ("zhong","重"), ("chong","重")] {
    let choices = try decoder.decode(key)
    check(choices.contains { $0.text == text && $0.consumed == key.count })
}
try check(decoder.next("北京", generation: 0).first?.text == "大学")
let split = try MPYFile(data: pack(rows.filter { $0.text != "北京大学" }), personal: false)
let path = try PinyinDecoder(base: split, personal: nil).decode("beijingdaxue")
check(path.first?.text == "北京大学" && path.first?.last == "大学")
let custom = try MPYFile(data: pack([("泥好","nihao","nh",1), ("北京","beijing","bj",1)], personal: true))
let mixed = PinyinDecoder(base: base, personal: custom)
try check(mixed.decode("nihao").first?.text == "泥好")
try check(mixed.next("北京", generation: 1).first?.text == "大学")
try check(MPYFile(data: pack([], personal: true, rev: 2)).words == 0)
for offset in [8, 24, 96, 102, 116, 96 + 24 * 13, 96 + 24 * 13 + 16 * 14 + 4] {
    var bad = data
    bad.put(0xffffffff, offset)
    bad.seal()
    check((try? MPYFile(data: bad, personal: false)) == nil)
}
var reversed = data
let firstIndex = 96 + 24 * 13 + 16 * 14
reversed.replaceSubrange(firstIndex..<(firstIndex + 8), with: data[(firstIndex + 8)..<(firstIndex + 16)])
reversed.seal()
check((try? MPYFile(data: reversed, personal: false)) == nil)
var badSHA = data
badSHA[64] ^= 1
check((try? MPYFile(data: badSHA, personal: false)) == nil)
check((try? MPYFile(data: data.dropLast(), personal: false)) == nil)

let many: [Row] = (1...800).map { ("字\($0)", "zi", "z", $0) }
let url = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
try pack(many).write(to: url)
defer { try? FileManager.default.removeItem(at: url) }
let large = try MPYFile(url: url, personal: false)
let list = try large.lookup("zi", short: false, complete: true, limit: 32)
check(list.exact.count == 32 && list.exact.first?.text == "字800" && list.exact.last?.freq == 769)

var session = PinyinSession()
_ = session.send(.type("z"))
let values = try PinyinDecoder(base: large, personal: nil).decode("z", generation: session.generation)
session.receive(values, generation: session.generation)
_ = session.send(.page(1))
let pageHead = session.visible.first!.text
check(session.visible.count == 5 && session.send(.space) == [.insert(pageHead)])
for c in "nihao" { _ = session.send(.type(String(c))) }
session.receive(try decoder.decode(session.raw, generation: session.generation), generation: session.generation)
let partial = session.visible.firstIndex { $0.text == "你" && $0.consumed == 2 }!
_ = session.send(.pick(partial))
check(session.selected == "你" && session.raw == "hao")
_ = session.send(.delete)
check(session.raw == "nihao")
_ = session.send(.delete)
check(session.raw == "niha")
check(!session.beginVoice { _ in false } && session.raw == "niha")
check(session.beginVoice { $0 == "niha" } && session.send(.type("x")).isEmpty)
_ = session.send(.reset)
session.setSecure(true)
check(session.send(.type("x")) == [.insert("x")] && !session.beginVoice { _ in true })
session.setSecure(false)
for c in "nihao" { _ = session.send(.type(String(c))) }
let stale = session.generation
check(session.send(.enter) == [.insert("nihao")])
session.receive(try decoder.decode("nihao", generation: stale), generation: stale)
check(session.candidates.isEmpty && session.send(.enter) == [.insert("\n")])
for event in [PinyinSession.Event.type("，"), .numbers, .toggle] {
    for c in "nihao" { _ = session.send(.type(String(c))) }
    session.receive(try decoder.decode(session.raw, generation: session.generation), generation: session.generation)
    check(session.send(event) == [.insert(event == .type("，") ? "你好，" : "你好")])
}
check(session.send(.type("G")) == [.insert("G")])
_ = session.send(.toggle)
for _ in 0..<64 { _ = session.send(.type("a")) }
check(session.send(.type("b")) == [.limit] && session.raw.count == 64)
_ = session.send(.reset)
check(session.send(.delete) == [.delete])
check(session.send(.space) == [.insert(" ")])
print("MPY1, decoder and session baseline tests passed")

// MARK: - 2. Expanded Candidate Limit (64 / 100) & Unpaged Selection & Stale Anti-Flash

let largeDecoder = PinyinDecoder(base: large, personal: nil)
let default32 = try largeDecoder.decode("zi", generation: 1).filter { $0.consumed == 2 }
let normal64 = try largeDecoder.decode("zi", generation: 1, limit: 64).filter { $0.consumed == 2 }
let expanded100 = try largeDecoder.decode("zi", generation: 1, limit: 100).filter { $0.consumed == 2 }
check(default32.count == 32 && default32.contains { $0.text == "字800" })
check(normal64.count == 64 && normal64.contains { $0.text == "字800" } && normal64.contains { $0.text == "字737" })
check(expanded100.count == 100 && expanded100.contains { $0.text == "字800" } && expanded100.contains { $0.text == "字701" })

var unpaged = PinyinSession()
_ = unpaged.send(.type("z"))
_ = unpaged.send(.type("i"))
let c100 = try largeDecoder.decode(unpaged.raw, generation: unpaged.generation, limit: 100)
unpaged.receive(c100, generation: unpaged.generation)
check(unpaged.candidates.count >= 100 && !unpaged.isStale)
// Pick 75th candidate directly (index 74, well past old 5-item page lock)
let picked75 = unpaged.candidates[74].text
check(unpaged.send(.pickCandidate(74)) == [.insert(picked75)])

// Stale candidate retention prevents white flash between keystrokes while keeping .candidates clean
_ = unpaged.send(.type("z"))
unpaged.receive(try largeDecoder.decode("z", generation: unpaged.generation, limit: 64), generation: unpaged.generation)
check(unpaged.candidates.count >= 64)
let prevCount = unpaged.candidates.count
_ = unpaged.send(.type("i"))
check(unpaged.candidates.isEmpty && unpaged.isStale && unpaged.displayCandidates.count == prevCount)
unpaged.receive(try largeDecoder.decode("zi", generation: unpaged.generation, limit: 64), generation: unpaged.generation)
check(!unpaged.isStale && unpaged.candidates.count >= 64 && unpaged.displayCandidates.count == unpaged.candidates.count)
_ = unpaged.send(.reset)
check(unpaged.candidates.isEmpty && unpaged.displayCandidates.isEmpty && !unpaged.isStale)
print("Expanded limit (64/100), unpaged pickCandidate, and stale anti-flash tests passed")

// MARK: - 3. MPY1 40 MiB Capacity Expansion

check(MPYFile.maxBaseSize == 40 * 1024 * 1024)
check(MPYFile.maxPersonalSize == 512 * 1024)
// Build a valid base pack > 8.5 MiB (exceeding old 8 MiB ceiling, under new 40 MiB limit)
let longTextSuffix = String(repeating: "测", count: 40) // 120 bytes UTF-8
let bigRows: [Row] = (0..<48_000).map { i in
    let id = String(format: "%05d", i)
    return ("\(id)\(longTextSuffix)", "ceshi", "cs", i + 1)
}
let bigData = pack(bigRows, personal: false)
check(bigData.count > 8_388_608 && bigData.count < MPYFile.maxBaseSize)
let bigURL = FileManager.default.temporaryDirectory.appendingPathComponent("big-\(UUID().uuidString).pack")
try bigData.write(to: bigURL)
defer { try? FileManager.default.removeItem(at: bigURL) }
let bigFile = try MPYFile(url: bigURL, personal: false, bundled: true)
check(bigFile.byteSize == bigData.count && bigFile.words == 48_000)
let bigHits = try bigFile.lookup("ceshi", short: false, complete: false, limit: 10)
check(bigHits.exact.count == 10 && bigHits.exact.first?.freq == 48_000)
print("MPY1 40 MiB capacity test passed (\(bigData.count) bytes)")

// MARK: - 4. MPA1 AssocPack Sidecar & Base Fallback

let assocData = try AssocPack.encode(entries: [
    ("今天", [("天气", 29000), ("下午", 30000), ("晚上", 29500)]),
    ("微信", [("好友", 28200), ("群", 30240), ("支付", 29200)]),
    ("手机", [("电量", 27800), ("号", 29900), ("屏幕", 28600)])
])
let assocMem = try AssocPack(data: assocData)
check(assocMem.sources == 3 && assocMem.edges == 9)
let assocURL = FileManager.default.temporaryDirectory.appendingPathComponent("assoc-\(UUID().uuidString).pack")
try assocData.write(to: assocURL)
defer { try? FileManager.default.removeItem(at: assocURL) }
let assocDisk = try AssocPack(url: assocURL, bundled: false)
let jtNext = try assocDisk.next("今天")
check(jtNext.map { $0.text } == ["下午", "晚上", "天气"])
let wxNext = try assocDisk.next("微信", limit: 2)
check(wxNext.map { $0.text } == ["群", "支付"])
try check(assocDisk.next("不存在的词").isEmpty)

// Corrupt MPA1 rejection
var badAssocSHA = assocData
badAssocSHA[32] ^= 1
check((try? AssocPack(data: badAssocSHA)) == nil)
var badAssocMagic = assocData
badAssocMagic[0] = 0x58
check((try? AssocPack(data: badAssocMagic)) == nil)
check((try? AssocPack(data: assocData.dropLast())) == nil)

// Decoder prefers AssocPack and gracefully falls back to base-zh.pack edges
let assocDecoder = PinyinDecoder(base: base, personal: nil, assoc: assocDisk)
try check(assocDecoder.next("微信", generation: 7).map { $0.text } == ["群", "支付", "好友"])
try check(assocDecoder.next("北京", generation: 7).first?.text == "大学") // falls back to base-zh.pack
print("MPA1 AssocPack parsing, corruption rejection, and fallback tests passed")

// MARK: - 5. Bilingual English Pack Completion, Typo Correction & Mixed Zh-En Input

let enRows: [Row] = [
    ("AI", "ai", "ai", 50000),
    ("ChatGPT", "chatgpt", "chatgpt", 45000),
    ("Docker", "docker", "docker", 48000),
    ("GitHub", "github", "github", 60000),
    ("Kubernetes", "kubernetes", "kubernetes", 30000),
    ("hello", "hello", "hello", 80000),
    ("world", "world", "world", 75000)
]
let enPack = try MPYFile(data: pack(enRows, personal: false), personal: false)
let bilingual = PinyinDecoder(base: base, personal: nil, english: enPack, assoc: assocDisk)

// Offline English completion & casing preservation
let enDock = try bilingual.decodeEnglish("dock")
check(enDock.first == "Docker")
let enKube = try bilingual.decodeEnglish("kuber")
check(enKube.first == "Kubernetes")
let enCap = try bilingual.decodeEnglish("Hel")
check(enCap.first == "Hello")
// 1-edit transposition & deletion typo correction
let enTypo1 = try bilingual.decodeEnglish("githbu")
check(enTypo1.contains("GitHub"))
let enTypo2 = try bilingual.decodeEnglish("dockker")
check(enTypo2.contains("Docker"))

// Chinese mode seamless mixed input
let mixGitHub = try bilingual.decode("github")
check(mixGitHub.first?.text == "GitHub")
let mixAI = try bilingual.decode("aimoxing")
check(mixAI.contains { $0.text == "AI模型" && $0.consumed == 8 })
let mixDocker = try bilingual.decode("yongdocker")
check(mixDocker.contains { $0.text == "用Docker" && $0.consumed == 10 })

// Anti-hijack (2-letter/element English + English short-key block) & Fuzzy/Typo Chinese recovery
let fuzzyBase = try MPYFile(data: pack([
    ("地", "di", "d", 360_000), ("第", "di", "d", 4_000),
    ("那", "na", "n", 590_000), ("和", "he", "h", 6_600_000), ("给", "gei", "g", 590_000),
    ("你", "ni", "n", 1_500_000), ("好", "hao", "h", 6_400_000), ("我", "wo", "w", 5_000_000),
    ("应", "ying", "y", 50_000), ("字", "zi", "z", 50_000), ("到", "dao", "d", 200_000),
    ("不好", "buhao", "bh", 40_000), ("以", "yi", "y", 300_000), ("上", "shang", "s", 500_000),
    ("你好", "nihao", "nh", 180_000), ("我们", "women", "wm", 1_500_000),
    ("什么", "shenme", "sm", 400_000), ("应该", "yinggai", "yg", 300_000),
    ("知道", "zhidao", "zd", 300_000), ("时候", "shihou", "sh", 250_000),
    ("死后", "sihou", "sh", 18_000), ("真的", "zhende", "zd", 480_000),
    ("不好意思", "buhaoyisi", "bhys", 150_000), ("可以", "keyi", "ky", 1_500_000),
    ("喜欢", "xihuan", "xh", 260_000), ("觉得", "juede", "jd", 280_000),
    ("略", "lve", "l", 8_000), ("女", "nv", "n", 50_000),
    ("所以", "suoyi", "sy", 1_700_000), ("怎么样", "zenmeyang", "zmy", 150_000),
    ("iPad Air", "ipadair", "i", 1_500)
], personal: false), personal: false)
let fuzzyEn = try MPYFile(data: pack([
    ("AI", "ai", "ai", 500_000), ("Docker", "docker", "docker", 500_000), ("GitHub", "github", "github", 500_000),
    ("di", "di", "di", 2_000), ("Na", "na", "na", 12_000), ("He", "he", "he", 518_000),
    ("he", "he", "he", 518_000), ("woken", "woken", "woken", 1_000)
], personal: false), personal: false)
let fuzzyDec = PinyinDecoder(base: fuzzyBase, personal: nil, english: fuzzyEn)
for (key, first, forbid) in [("di", "地", ["di"]), ("na", "那", ["Na"]), ("he", "和", ["He", "he"])] {
    let got = try fuzzyDec.decode(key, limit: 5).map { $0.text }
    check(got.first == first)
    for bad in forbid { check(!got.contains(bad)) }
}
for (key, want, maxIdx) in [
    ("yingai", "应该", 0), ("zidao", "知道", 0), ("sihou", "时候", 2),
    ("zende", "真的", 0), ("zenmeyan", "怎么样", 0), ("shuoyi", "所以", 0),
    ("jvede", "觉得", 0), ("lue", "略", 0), ("nhiao", "你好", 0),
    ("womne", "我们", 0), ("shenem", "什么", 0), ("buhaoyis", "不好意思", 0),
    ("niihao", "你好", 0), ("kyei", "可以", 0), ("woken", "我们", 0),
    ("xihuna", "喜欢", 0), ("yingagi", "应该", 0), ("nihoa", "你好", 0),
    ("shenne", "什么", 0), ("wommen", "我们", 0)
] {
    let got = try fuzzyDec.decode(key, limit: 5)
    let idx = got.firstIndex { $0.text == want && $0.consumed == key.utf8.count }
    check(idx != nil && idx! <= maxIdx)
}
try check(!fuzzyDec.decode("nhiao", limit: 5).contains { $0.text.contains("iPad") })
print("Bilingual English completion, anti-hijack, fuzzy/typo recovery, and mixed zh-en tests passed")

// MARK: - 6. Multi-Pack Priority (Personal > Domain > Base) & Max 4 Domains

let domainChip = try MPYFile(data: pack([("光刻机", "guangkeji", "gkj", 500), ("你好", "nihao", "nh", 200)], personal: false), personal: false)
let domainAI = try MPYFile(data: pack([("大模型", "damoxing", "dmx", 500)], personal: false), personal: false)
let multiDecoder = PinyinDecoder(base: base, personal: custom, english: enPack, assoc: assocDisk, domains: [domainChip, domainAI])
try check(multiDecoder.decode("gkj").first?.text == "光刻机")
try check(multiDecoder.decode("damoxing").first?.text == "大模型")
// Personal pinned word still outranks domain & base
try check(multiDecoder.decode("nihao").first?.text == "泥好")
// Domain (+96 bonus) outranks base when personal doesn't override
let domainOnly = PinyinDecoder(base: base, personal: nil, domains: [
    try MPYFile(data: pack([("拟好", "nihao", "nh", 200)], personal: false), personal: false)
])
try check(domainOnly.decode("nihao").first?.text == "拟好")
print("Multi-pack priority tests passed")

// MARK: - 7. Optional Cross-Platform Golden Vectors & Real v2 Pack Verification

if CommandLine.arguments.count >= 2 {
    let fixtureArg = CommandLine.arguments[1]
    func fixture(_ name: String) throws -> Data {
        let dirURL = URL(fileURLWithPath: fixtureArg)
        var isDir: ObjCBool = false
        if FileManager.default.fileExists(atPath: dirURL.path, isDirectory: &isDir), isDir.boolValue {
            return try Data(contentsOf: dirURL.appendingPathComponent(name))
        }
        let task = Process(), output = Pipe()
        task.executableURL = URL(fileURLWithPath: "/usr/bin/git")
        task.arguments = ["show", fixtureArg + ":testdata/ime/" + name]
        task.standardOutput = output
        try task.run()
        let data = output.fileHandleForReading.readDataToEndOfFile()
        task.waitUntilExit()
        check(task.terminationStatus == 0)
        return data
    }
    let bytes = try fixture("base-sample.pack")
    let baseGolden = try MPYFile(data: bytes, personal: false)
    let personalGolden = try MPYFile(data: fixture("personal-sample.pack"))
    let enGolden = try MPYFile(data: fixture("base-en-sample.pack"), personal: false)
    let domainGoldenBytes = try fixture("domain-tech-sample.pack")
    let domainGolden = try MPYFile(data: domainGoldenBytes, personal: false)
    let assocGolden = try AssocPack(data: fixture("assoc-sample.pack"))
    let go = PinyinDecoder(base: baseGolden, personal: personalGolden)
    try check(MPYFile(data: fixture("personal-empty.pack")).words == 0)
    let spec = try JSONSerialization.jsonObject(with: fixture("vectors.json")) as! [String: Any]
    for (key, expected) in spec["decode"] as! [String: [[String: Any]]] {
        let actual = try go.decode(key, generation: 42)
        check(actual.count == expected.count)
        for (value, want) in zip(actual, expected) {
            check(value.text == want["Text"] as? String && value.last == want["Last"] as? String)
            check(value.consumed == want["Consumed"] as? Int && value.generation == want["Generation"] as? Int)
        }
    }
    // Verify Go-generated MPA1 sidecar golden vector
    let assocSpec = spec["assocNext"] as! [String: [[String: Any]]]
    for (src, expected) in assocSpec {
        let actual = try assocGolden.next(src, limit: 5)
        check(actual.count == expected.count)
        for (got, want) in zip(actual, expected) {
            check(got.text == want["Target"] as? String && got.weight == want["Weight"] as? Int)
        }
    }
    // Verify multi-pack overlay golden vectors
    let multiGolden = PinyinDecoder(base: baseGolden, personal: personalGolden, english: enGolden, assoc: assocGolden, domains: [domainGolden])
    try check(multiGolden.next("北京", generation: 42).first?.text == "天气")
    try check(multiGolden.decode("guangkejiao").first?.text == "光刻胶")
    try check(multiGolden.decode("nihaogithub").first?.text == "泥好GitHub")
    try check(multiGolden.decodeEnglish("gith").first == "GitHub")
    try check(multiGolden.decodeEnglish("githbu").first == "GitHub")
    for (field, offset) in spec["corruptXor255ThenRehashExceptSha"] as! [String: Int] {
        var bad = bytes
        bad[offset] ^= 255
        if field != "sha" { bad.seal() }
        check((try? MPYFile(data: bad, personal: false)) == nil)
    }
    let ops = spec["applyIMEPack"] as! [[String: Any]]
    check(ops.count == 4)
    let goldenDomainsDir = FileManager.default.temporaryDirectory.appendingPathComponent("golden-domains-\(UUID().uuidString)")
    defer { try? FileManager.default.removeItem(at: goldenDomainsDir) }
    let store = IMEPackStore(root: nil, keychain: MemoryEnvelope(), manifestKeychain: MemoryEnvelope(), domainsRoot: goldenDomainsDir)
    _ = try store.call(ops[0]) // select
    _ = try store.call(ops[1]) // recommend
    let recPacks = store.recommendedPacks()
    check(recPacks.count == 1 && recPacks[0].id == "tech-semi-ee" && recPacks[0].rev == "1" && recPacks[0].bytes == domainGoldenBytes.count)
    _ = try store.installDomainPack(id: recPacks[0].id, expectedSHA: recPacks[0].sha, expectedBytes: recPacks[0].bytes, data: domainGoldenBytes)
    check(store.installedDomainSHA(for: recPacks[0].id) == recPacks[0].sha)
    _ = try store.call(ops[2]) // install
    try check(NSDictionary(dictionary: store.call(nil)).isEqual(to: spec["imePackState"] as! [String: Any]))
    _ = try store.call(ops[3]) // remove
    check((try? store.call(ops[2])) == nil)
    print("Go golden binary (MPY1 + MPA1 + domain) and JSON vectors passed")
}

if CommandLine.arguments.count > 2 {
    let target = URL(fileURLWithPath: CommandLine.arguments[2])
    var isDir: ObjCBool = false
    FileManager.default.fileExists(atPath: target.path, isDirectory: &isDir)
    if isDir.boolValue {
        let baseURL = target.appendingPathComponent("base-zh.pack")
        let enURL = target.appendingPathComponent("base-en.pack")
        let assocURL = target.appendingPathComponent("assoc-zh.pack")
        let aiURL = target.appendingPathComponent("pack-tech-ai-dev.pack")
        let semiURL = target.appendingPathComponent("pack-tech-semi-ee.pack")
        let prodBase = try MPYFile(url: baseURL, personal: false, bundled: false)
        let prodEn = try MPYFile(url: enURL, personal: false, bundled: false)
        let prodAssoc = try AssocPack(url: assocURL, bundled: false)
        let prodAI = try MPYFile(url: aiURL, personal: false, bundled: false)
        let prodSemi = try MPYFile(url: semiURL, personal: false, bundled: false)
        check((250_000...320_000).contains(prodBase.words))
        check(prodEn.words == 72373)
        check(prodAssoc.edges == 360000)

        // Verify MPA1 real assoc-zh.pack collocations
        for (src, expected) in [("今天", ["天气", "晚上", "下午"]),
                                ("微信", ["群", "支付", "好友"]),
                                ("手机", ["号", "屏幕", "电量"])] {
            let links = try prodAssoc.next(src, limit: 5).map { $0.text }
            print("assoc \(src) -> \(links)")
            for want in expected {
                check(links.contains(want))
            }
        }

        // Verify real v2 bilingual + tech domain packs decoding
        let production = PinyinDecoder(base: prodBase, personal: nil, english: prodEn, assoc: prodAssoc, domains: [prodAI, prodSemi])
        for (key, expected) in [("nihao", "你好"), ("bjdx", "北京大学"), ("bei'jing", "北京"),
                                ("weixin", "微信"), ("guangkejiao", "光刻胶"), ("liupian", "流片"),
                                ("aimoxing", "AI模型"), ("cowos", "CoWoS"), ("hbm", "HBM"),
                                ("github", "GitHub"), ("dizhishipei", "低秩适配"), ("quoudianrong", "去耦电容"),
                                ("jintiantianqizhenhao", "今天天气真好"), ("womendouhenxihuan", "我们都很喜欢"),
                                ("yingai", "应该"), ("zidao", "知道"), ("sihou", "时候"),
                                ("nhiao", "你好"), ("womne", "我们"), ("shenem", "什么"),
                                ("buhaoyis", "不好意思"), ("niihao", "你好"), ("kyei", "可以"),
                                ("woken", "我们"), ("xihuna", "喜欢"), ("yingagi", "应该"),
                                ("nihoa", "你好"), ("shenne", "什么"), ("wommen", "我们"),
                                ("zende", "真的"), ("zenmeyan", "怎么样"), ("jvede", "觉得"),
                                // Multi-syllable / sentence-level local typo tolerance
                                ("jintaintianqi", "今天天气"), ("jintaintianqizhenhao", "今天天气真好"),
                                ("jintiantianqizenhao", "今天天气真好"), ("womnedouhenxihuan", "我们都很喜欢"),
                                ("wommendouhenxihuan", "我们都很喜欢"), ("zhegesihou", "这个时候"),
                                ("kyeima", "可以吗"), ("jintizntianqi", "今天天气"),
                                ("womemdouqu", "我们都去"), ("niihaoma", "你好吗"),
                                ("mingtinwanshang", "明天晚上")] {
            let choices = try production.decode(key, limit: 16)
            let hitIndex = choices.firstIndex { $0.text == expected && $0.consumed == key.utf8.count }
            print("decode \(key) -> top=\(choices.prefix(5).map { "\($0.text)(\($0.consumed))" }) hit=\(hitIndex.map { "#\($0 + 1)" } ?? "MISS")")
            check(hitIndex != nil && hitIndex! < 5)
        }

        // Verify cursor-context association longest-match (4/3/2/1 chars) on real assoc-zh.pack
        let ctxLinks = try production.nextForContext("我觉得今天", generation: 7, extra: ["自定义词"])
        check(ctxLinks.first?.text == "自定义词")
        check(ctxLinks.contains { $0.text == "天气" } && ctxLinks.contains { $0.text == "晚上" })
        let ctxWechat = try production.nextForContext("请发微信", generation: 8)
        check(ctxWechat.contains { $0.text == "群" } && ctxWechat.contains { $0.text == "支付" })
        // Verify polyphone & 2-letter English/Traditional anti-hijack on real v2 packs
        for (key, first, forbid) in [
            ("di", "地", ["的", "di", "提"]),
            ("fou", "否", ["不", "妚", "紑"]),
            ("liao", "聊", ["了"]),
            ("hu", "户", ["和", "戏", "核"]),
            ("na", "那", ["Na", "内", "南"]),
            ("he", "和", ["He", "he"]),
            ("gei", "给", ["給"])
        ] {
            let top5 = Array((try production.decode(key, limit: 16)).prefix(5))
            print("clean \(key) -> top5=\(top5.map { "\($0.text)(\($0.consumed))" })")
            check(top5.first?.text == first)
            for bad in forbid {
                check(!top5.contains { $0.text == bad })
            }
        }

        // Verify real domains-manifest.json round-trips through op: "recommend" + installDomainPack
        let manifestURL = target.appendingPathComponent("domains-manifest.json")
        let manifestObj = try JSONSerialization.jsonObject(with: Data(contentsOf: manifestURL)) as! [String: Any]
        let prodDomainsDir = FileManager.default.temporaryDirectory.appendingPathComponent("prod-domains-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: prodDomainsDir) }
        let prodStore = IMEPackStore(root: nil, keychain: MemoryEnvelope(), manifestKeychain: MemoryEnvelope(), domainsRoot: prodDomainsDir)
        let srcID = String(repeating: "f", count: 32)
        _ = try prodStore.call(["op": "select", "source": srcID, "epoch": "1"])
        _ = try prodStore.call(["op": "recommend", "source": srcID, "epoch": "1", "packs": manifestObj["packs"]!])
        for rec in prodStore.recommendedPacks() {
            let packData = try Data(contentsOf: target.appendingPathComponent("pack-\(rec.id).pack"))
            _ = try prodStore.installDomainPack(id: rec.id, expectedSHA: rec.sha, expectedBytes: rec.bytes, data: packData)
            check(prodStore.installedDomainSHA(for: rec.id) == rec.sha)
        }
        check(prodStore.installedDomainURLs().count == 2)
        print("Real v2 bilingual + assoc + tech domain packs verified")
    } else {
        let production = try PinyinDecoder(base: MPYFile(url: target, personal: false), personal: nil)
        for (key, expected) in [("nihao", "你好"), ("beijing", "北京"), ("bei'jing", "北京"),
                                ("bjdx", "北京大学"), ("beijingdaxue", "北京大学"), ("jintiantianqi", "今天天气")] {
            let first = try production.decode(key).first
            print(key, first?.text ?? "")
            check(first?.text == expected && first?.consumed == key.utf8.count)
        }
    }
}

// MARK: - 8. IMEPackStore Personal + Free-Account Recommended Domain Packs & Atomic Sandbox Install

final class MemoryEnvelope: IMEEnvelopeStorage {
    var bytes: Data?
    var fail = false
    func read() -> Data? { bytes }
    func remove() { bytes = nil }
    func write(_ data: Data) throws {
        if fail { throw MPYError.unavailable }
        bytes = data
    }
}

let scratch = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
let freeDomainsDir = FileManager.default.temporaryDirectory.appendingPathComponent("domains-\(UUID().uuidString)")
defer {
    try? FileManager.default.removeItem(at: scratch)
    try? FileManager.default.removeItem(at: freeDomainsDir)
}

for root in [nil, scratch] {
    let envelope = MemoryEnvelope()
    let manifestEnv = MemoryEnvelope()
    let domainsOverride: URL? = root == nil ? freeDomainsDir : nil
    let store = IMEPackStore(root: root, keychain: envelope, manifestKeychain: manifestEnv, domainsRoot: domainsOverride)
    let source = String(repeating: "a", count: 32)
    func install(_ data: Data) throws -> [String: Any] {
        let file = try MPYFile(data: data)
        return ["op": "install", "source": source, "epoch": "1", "base": 1,
                "rev": String(file.revision), "sha": file.sha, "data": data.base64EncodedString()]
    }
    let first = try install(pack([("你", "ni", "n", 10)], personal: true))
    let conflict = try install(pack([("好", "hao", "h", 10)], personal: true))
    let empty = try install(pack([], personal: true, rev: 3))
    check((try? store.call(first)) == nil)
    _ = try store.call(["op": "select", "source": source, "epoch": "1"])
    let stampBefore = store.fastStamp()
    _ = try store.call(first)
    let stampAfter = store.fastStamp()
    check(stampBefore != stampAfter && stampAfter == store.fastStamp())
    check((try? store.call(conflict)) == nil)
    try check(store.snapshot()?.words == 1)
    if root == nil {
        envelope.fail = true
        check((try? store.call(empty)) == nil)
        try check(store.snapshot()?.words == 1)
        envelope.fail = false
        let oversized = try install(pack(many, personal: true, rev: 2))
        do { _ = try store.call(oversized); fatalError("accepted oversized package") }
        catch MPYError.tooLarge {}
        try check(store.snapshot() == nil && store.call(nil)["rev"] as? String == "1")
    }
    _ = try store.call(empty)
    try check(store.snapshot()?.words == 0)
    check((try? store.call(first)) == nil)
    _ = try store.call(["op": "remove", "source": source, "epoch": "2"])
    check((try? store.call(empty)) == nil)
    try check(store.snapshot() == nil)

    // Test op: "recommend" (matching Go wire contract) + whole-file SHA-256 verified atomic domain pack install + pruning
    _ = try store.call(["op": "select", "source": source, "epoch": "3"])
    let chipData = pack([("光刻机", "guangkeji", "gkj", 500)], personal: false)
    let aiData = pack([("大模型", "damoxing", "dmx", 500)], personal: false)
    let chipSHA = Data(SHA256.hash(data: chipData)).map { String(format: "%02x", $0) }.joined()
    let aiSHA = Data(SHA256.hash(data: aiData)).map { String(format: "%02x", $0) }.joined()
    let chipHeaderSHA = try MPYFile(data: chipData, personal: false).sha
    check(chipSHA != chipHeaderSHA)

    // Reject stale epoch or wrong source on recommend
    check((try? store.call(["op": "recommend", "source": source, "epoch": "2", "packs": []])) == nil)

    _ = try store.call([
        "op": "recommend",
        "source": source,
        "epoch": "3",
        "packs": [
            ["id": "tech-semi-ee", "rev": "1", "sha": chipSHA, "bytes": chipData.count, "url": "https://example.com/pack-tech-semi-ee.pack"],
            ["id": "tech-ai-dev", "rev": "2", "sha": aiSHA, "bytes": aiData.count, "url": "https://example.com/pack-tech-ai-dev.pack"]
        ]
    ])
    let recs = store.recommendedPacks()
    check(recs.count == 2 && recs[0].id == "tech-semi-ee" && recs[0].rev == "1" && recs[1].id == "tech-ai-dev" && recs[1].rev == "2")
    // Reject bad ID, numeric rev, non-https URL, or > 4 packs
    check((try? store.call(["op": "recommend", "source": source, "epoch": "3", "packs": [
        ["id": "bad!", "rev": "1", "sha": chipSHA, "bytes": chipData.count, "url": "https://example.com/a.pack"]
    ]])) == nil)
    check((try? store.call(["op": "recommend", "source": source, "epoch": "3", "packs": [
        ["id": "tech-semi-ee", "rev": 1, "sha": chipSHA, "bytes": chipData.count, "url": "https://example.com/a.pack"]
    ]])) == nil)
    check((try? store.call(["op": "recommend", "source": source, "epoch": "3", "packs": [
        ["id": "tech-semi-ee", "rev": "1", "sha": chipSHA, "bytes": chipData.count, "url": "http://example.com/a.pack"]
    ]])) == nil)
    check((try? store.call(["op": "recommend", "source": source, "epoch": "3", "packs": (1...5).map { i in
        ["id": "p\(i)", "rev": "1", "sha": chipSHA, "bytes": chipData.count, "url": "https://example.com/p\(i).pack"]
    }])) == nil)

    // Reject tampered SHA or header-only SHA on installDomainPack
    check((try? store.installDomainPack(id: "tech-semi-ee", expectedSHA: aiSHA, expectedBytes: chipData.count, data: chipData)) == nil)
    check((try? store.installDomainPack(id: "tech-semi-ee", expectedSHA: chipHeaderSHA, expectedBytes: chipData.count, data: chipData)) == nil)
    _ = try store.installDomainPack(id: "tech-semi-ee", expectedSHA: chipSHA, expectedBytes: chipData.count, data: chipData)
    _ = try store.installDomainPack(id: "tech-ai-dev", expectedSHA: aiSHA, expectedBytes: aiData.count, data: aiData)
    check(store.installedDomainSHA(for: "tech-semi-ee") == chipSHA)
    check(store.installedDomainURLs().map { $0.deletingPathExtension().lastPathComponent } == ["tech-semi-ee", "tech-ai-dev"])

    // Updating recommendations prunes obsolete packs
    _ = try store.call([
        "op": "recommend",
        "source": source,
        "epoch": "3",
        "packs": [
            ["id": "tech-ai-dev", "rev": "2", "sha": aiSHA, "bytes": aiData.count, "url": "https://example.com/pack-tech-ai-dev.pack"]
        ]
    ])
    check(store.installedDomainURLs().map { $0.deletingPathExtension().lastPathComponent } == ["tech-ai-dev"])
    check(store.installedDomainSHA(for: "tech-semi-ee") == nil)
}
print("File and simulated Keychain install, rollback, limit, removal and free-account domain packs passed")

// MARK: - 9. InputFieldProfile: AutoFill Prompts, Numpad/Numbers Layout, Temporary English & Return Keys

// 9.1 AutoFill prompt classification (non-password + misconfigured non-secure password fields)
let otpProfile = InputFieldProfile(keyboardKind: .default, contentKind: .oneTimeCode)
check(otpProfile.autofill?.kind == .oneTimeCode)
check(otpProfile.autofill?.symbolName == "lock.shield")
check(otpProfile.autofill?.fullTitle == "验证码 · 切系统填充")
check(otpProfile.autofill?.compactTitle == "系统填充")
check(otpProfile.preferredLayout == .numpad(.letters))
check(otpProfile.forcesEnglish && otpProfile.isOneTimeCode)

for accountContent: InputFieldProfile.ContentKind in [.username, .password, .newPassword] {
    let p = InputFieldProfile(keyboardKind: .default, contentKind: accountContent, isSecure: false)
    check(p.autofill?.kind == .account)
    check(p.autofill?.symbolName == "key.fill")
    check(p.autofill?.fullTitle == "自动填充 · 切系统键盘")
    check(p.autofill?.compactTitle == "自动填充")
    check(p.forcesEnglish)
    check(p.preferredLayout == .letters)
}

let emailProfile = InputFieldProfile(keyboardKind: .default, contentKind: .emailAddress)
check(emailProfile.autofill?.kind == .email && emailProfile.autofill?.fullTitle == "自动填充")
check(emailProfile.autofill?.symbolName == "key.fill" && emailProfile.forcesEnglish && emailProfile.preferredLayout == .letters)

let phoneProfile = InputFieldProfile(keyboardKind: .default, contentKind: .telephoneNumber)
check(phoneProfile.autofill?.kind == .telephone && phoneProfile.autofill?.fullTitle == "自动填充")
check(phoneProfile.preferredLayout == .numpad(.phoneSymbols) && phoneProfile.forcesEnglish)

let ccNum = InputFieldProfile(keyboardKind: .default, contentKind: .creditCardNumber)
check(ccNum.autofill?.kind == .creditCard && ccNum.preferredLayout == .numpad(.letters) && ccNum.forcesEnglish)

let ccCvv = InputFieldProfile(keyboardKind: .default, contentKind: .creditCardSecurityCode)
check(ccCvv.autofill?.kind == .creditCard && ccCvv.preferredLayout == .numpad(.letters) && ccCvv.forcesEnglish)

let ccName = InputFieldProfile(keyboardKind: .default, contentKind: .creditCardName)
check(ccName.autofill?.kind == .creditCard && ccName.preferredLayout == .letters)

let ccExp = InputFieldProfile(keyboardKind: .numbersAndPunctuation, contentKind: .creditCardExpiration)
check(ccExp.autofill?.kind == .creditCard && ccExp.preferredLayout == .numbers && ccExp.forcesEnglish)

// Secure fields suppress autofill capsule (system handles them) while still honoring numeric pad layout
let securePwd = InputFieldProfile(keyboardKind: .default, contentKind: .password, isSecure: true)
check(securePwd.autofill == nil && securePwd.forcesEnglish && securePwd.preferredLayout == .letters)
let securePin = InputFieldProfile(keyboardKind: .numberPad, contentKind: .none, isSecure: true)
check(securePin.autofill == nil && securePin.forcesEnglish && securePin.preferredLayout == .numpad(.letters))

// Plain & URL fields do not show autofill capsule
let plainField = InputFieldProfile()
check(plainField.autofill == nil && !plainField.forcesEnglish && plainField.preferredLayout == .letters)
let urlField = InputFieldProfile(keyboardKind: .url, contentKind: .url)
check(urlField.autofill == nil && urlField.forcesEnglish && urlField.preferredLayout == .letters)

// 9.2 Numpad / numbers / letters layout selection
check(InputFieldProfile(keyboardKind: .numberPad).preferredLayout == .numpad(.letters))
check(InputFieldProfile(keyboardKind: .asciiCapableNumberPad).preferredLayout == .numpad(.letters))
check(InputFieldProfile(keyboardKind: .decimalPad).preferredLayout == .numpad(.decimal))
check(InputFieldProfile(keyboardKind: .phonePad).preferredLayout == .numpad(.phoneSymbols))
check(InputFieldProfile(keyboardKind: .numbersAndPunctuation).preferredLayout == .numbers)
check(!InputFieldProfile(keyboardKind: .numbersAndPunctuation).forcesEnglish)
check(InputFieldProfile(keyboardKind: .decimalPad, contentKind: .oneTimeCode).preferredLayout == .numpad(.decimal))
check(InputFieldProfile(keyboardKind: .phonePad, contentKind: .oneTimeCode).preferredLayout == .numpad(.phoneSymbols))

for kb: InputFieldProfile.KeyboardKind in [.emailAddress, .url, .asciiCapable, .twitter, .webSearch] {
    let p = InputFieldProfile(keyboardKind: kb)
    check(p.preferredLayout == .letters && p.forcesEnglish)
}

// 9.3 Temporary English override never overwrites user's Chinese/English preference
var prefSession = PinyinSession()
check(prefSession.chinese && prefSession.enabled)
prefSession.setFieldForcesEnglish(true)
check(prefSession.chinese && !prefSession.enabled)
check(prefSession.send(.type("a")) == [.insert("a")])
// Returning to normal field restores Chinese preference
prefSession.setFieldForcesEnglish(false)
check(prefSession.chinese && prefSession.enabled)
check(prefSession.send(.type("n")).isEmpty && prefSession.raw == "n")
_ = prefSession.send(.reset)

// User manually toggling to Chinese inside a forced-English field (e.g. Safari webSearch) does not corrupt preference
prefSession.setFieldForcesEnglish(true)
check(!prefSession.enabled)
_ = prefSession.send(.toggle)
check(prefSession.enabled && prefSession.chinese)
// Moving to another forced-English field resets manual override back to English
prefSession.setFieldForcesEnglish(true, resetManualOverride: true)
check(!prefSession.enabled && prefSession.chinese)
// Leaving back to normal field restores Chinese
prefSession.setFieldForcesEnglish(false)
check(prefSession.enabled && prefSession.chinese)

// User who prefers English keeps English after leaving a forced-English field (even after manual toggle inside it)
_ = prefSession.send(.toggle)
check(!prefSession.chinese && !prefSession.enabled)
prefSession.setFieldForcesEnglish(true)
_ = prefSession.send(.toggle)
check(prefSession.enabled && !prefSession.chinese)
prefSession.setFieldForcesEnglish(false)
check(!prefSession.enabled && !prefSession.chinese)

// 9.4 OTP vs general clipboard hint label mapping
check(otpProfile.clipboardHintLabel(for: [.number]) == "粘贴验证码")
check(otpProfile.clipboardHintLabel(for: [.number, .phoneNumber]) == "粘贴验证码")
check(otpProfile.clipboardHintLabel(for: [.webURL]) == "粘贴网址")
check(otpProfile.clipboardHintLabel(for: [.emailAddress]) == "粘贴邮箱")
check(otpProfile.clipboardHintLabel(for: []) == "粘贴剪贴板")

check(plainField.clipboardHintLabel(for: [.number]) == "粘贴数字")
check(plainField.clipboardHintLabel(for: [.phoneNumber]) == "粘贴号码")
check(plainField.clipboardHintLabel(for: [.emailAddress]) == "粘贴邮箱")
check(plainField.clipboardHintLabel(for: [.webURL]) == "粘贴网址")
check(plainField.clipboardHintLabel(for: []) == "粘贴剪贴板")

// 9.5 Return key display mapping
let expectedReturns: [(InputFieldProfile.ReturnKeyKind, String, Bool)] = [
    (.go, "前往", true),
    (.search, "搜索", true),
    (.google, "搜索", true),
    (.yahoo, "搜索", true),
    (.send, "发送", true),
    (.done, "完成", true),
    (.next, "下一项", true),
    (.join, "加入", true),
    (.continue, "继续", true),
    (.route, "路线", true),
    (.emergencyCall, "紧急呼叫", true),
    (.default, "换行", false)
]
for (kind, wantTitle, wantAction) in expectedReturns {
    let got = InputFieldProfile.returnKeyDisplay(for: kind)
    check(got.title == wantTitle && got.isAction == wantAction)
}
print("InputFieldProfile autofill, numpad, temporary English override, OTP clipboard, and return key tests passed")

// MARK: - 10. ClipboardLinkExtractor: Real-World Share Snippets, Balanced Parens, Pure vs Mixed, Security & Boundaries

// 10.1 Xiaohongshu / Douyin / Bilibili / Taobao / Weibo / Zhihu / WeChat / YouTube / X / GitHub
do {
    let xhs = ClipboardLinkExtractor.extract("78 某某发布了小红书笔记，快来看吧！😆 http://xhslink.com/a/abc123 复制本条信息，打开【小红书】App查看精彩内容！")
    check(xhs == ExtractedLink(url: "http://xhslink.com/a/abc123", isPureURL: false, displayHost: "xhslink.com"))

    let xhsGlued = ClipboardLinkExtractor.extract("78标题😆http://xhslink.com/o/1a2B3c复制本条信息，打开【小红书】")
    check(xhsGlued == ExtractedLink(url: "http://xhslink.com/o/1a2B3c", isPureURL: false, displayHost: "xhslink.com"))

    let douyin = ClipboardLinkExtractor.extract("6.48 复制打开抖音 https://v.douyin.com/iAbCdEf/ 09/12")
    check(douyin == ExtractedLink(url: "https://v.douyin.com/iAbCdEf/", isPureURL: false, displayHost: "v.douyin.com"))

    let douyinGlued = ClipboardLinkExtractor.extract("复制此链接https://v.douyin.com/iAbCdEf/打开抖音")
    check(douyinGlued == ExtractedLink(url: "https://v.douyin.com/iAbCdEf/", isPureURL: false, displayHost: "v.douyin.com"))

    let bili = ClipboardLinkExtractor.extract("【视频标题】 https://b23.tv/xyz789")
    check(bili == ExtractedLink(url: "https://b23.tv/xyz789", isPureURL: false, displayHost: "b23.tv"))

    let biliWWW = ClipboardLinkExtractor.extract("【合集】https://www.bilibili.com/video/BV1xx411c7mD/?p=2")
    check(biliWWW == ExtractedLink(url: "https://www.bilibili.com/video/BV1xx411c7mD/?p=2", isPureURL: false, displayHost: "bilibili.com"))

    let taobao = ClipboardLinkExtractor.extract("79￥ CZ0001 xYzAbCd123￥ https://m.tb.cn/h.g5aBcDe?tk=AbCdEf  淘口令商品标题")
    check(taobao == ExtractedLink(url: "https://m.tb.cn/h.g5aBcDe?tk=AbCdEf", isPureURL: false, displayHost: "m.tb.cn"))

    let zhihu = ClipboardLinkExtractor.extract("【如何评价 Swift 6？- 知乎】https://www.zhihu.com/question/123456/answer/789012")
    check(zhihu == ExtractedLink(url: "https://www.zhihu.com/question/123456/answer/789012", isPureURL: false, displayHost: "zhihu.com"))

    let weibo = ClipboardLinkExtractor.extract("分享微博：https://weibo.com/123456/AbCdEf，太精彩了！")
    check(weibo == ExtractedLink(url: "https://weibo.com/123456/AbCdEf", isPureURL: false, displayHost: "weibo.com"))

    let wechat = ClipboardLinkExtractor.extract("《深度长文》https://mp.weixin.qq.com/s/AbCdEf123456_789-0！")
    check(wechat == ExtractedLink(url: "https://mp.weixin.qq.com/s/AbCdEf123456_789-0", isPureURL: false, displayHost: "mp.weixin.qq.com"))

    let yt = ClipboardLinkExtractor.extract("Watch this: https://youtu.be/dQw4w9WgXcQ?t=42.")
    check(yt == ExtractedLink(url: "https://youtu.be/dQw4w9WgXcQ?t=42", isPureURL: false, displayHost: "youtu.be"))

    let xPost = ClipboardLinkExtractor.extract("Post on X — https://x.com/swiftlang/status/1234567890")
    check(xPost == ExtractedLink(url: "https://x.com/swiftlang/status/1234567890", isPureURL: false, displayHost: "x.com"))

    let gh = ClipboardLinkExtractor.extract("Repo: https://github.com/apple/swift/pull/1234#issuecomment-5678;")
    check(gh == ExtractedLink(url: "https://github.com/apple/swift/pull/1234#issuecomment-5678", isPureURL: false, displayHost: "github.com"))
}

// 10.2 Balanced parentheses/brackets & fullwidth/ASCII trailing punctuation stripping
do {
    let parensInCN = ClipboardLinkExtractor.extract("推荐文章（https://example.com/a(b)/c?k=1&v=2#sec）快看！")
    check(parensInCN == ExtractedLink(url: "https://example.com/a(b)/c?k=1&v=2#sec", isPureURL: false, displayHost: "example.com"))

    let wikiPure = ClipboardLinkExtractor.extract("https://en.wikipedia.org/wiki/Swift_(programming_language)")
    check(wikiPure == ExtractedLink(url: "https://en.wikipedia.org/wiki/Swift_(programming_language)", isPureURL: true, displayHost: "en.wikipedia.org"))

    let wikiWrapped = ClipboardLinkExtractor.extract("See (https://en.wikipedia.org/wiki/Swift_(programming_language)).")
    check(wikiWrapped == ExtractedLink(url: "https://en.wikipedia.org/wiki/Swift_(programming_language)", isPureURL: false, displayHost: "en.wikipedia.org"))

    let mdLink = ClipboardLinkExtractor.extract("[Swift](https://swift.org/documentation/)")
    check(mdLink == ExtractedLink(url: "https://swift.org/documentation/", isPureURL: false, displayHost: "swift.org"))

    let bracketQuery = ClipboardLinkExtractor.extract("API: [https://example.com/api?a[0]=1&a[1]=2]")
    check(bracketQuery == ExtractedLink(url: "https://example.com/api?a[0]=1&a[1]=2", isPureURL: false, displayHost: "example.com"))

    let wrappers: [String] = [
        "【https://example.com/p】",
        "《https://example.com/p》",
        "「https://example.com/p」",
        "“https://example.com/p”",
        "‘https://example.com/p’",
        "\"https://example.com/p\"",
        "'https://example.com/p'",
        "<https://example.com/p>",
        "[https://example.com/p]",
        "(https://example.com/p)",
        "https://example.com/p，",
        "https://example.com/p。",
        "https://example.com/p！",
        "https://example.com/p？",
        "https://example.com/p；",
        "https://example.com/p：",
        "https://example.com/p、",
        "https://example.com/p...!",
        "https://example.com/p?,;:"
    ]
    for sample in wrappers {
        let got = ClipboardLinkExtractor.extract(sample)
        check(got == ExtractedLink(url: "https://example.com/p", isPureURL: false, displayHost: "example.com"))
    }
}

// 10.3 Multiple links take first valid; invalid leading http:// skipped cleanly
do {
    let multi = ClipboardLinkExtractor.extract("主链接 https://b23.tv/first123 备用 https://xhslink.com/second456")
    check(multi == ExtractedLink(url: "https://b23.tv/first123", isPureURL: false, displayHost: "b23.tv"))

    let skipBad = ClipboardLinkExtractor.extract("示例 http:// 无效，真正地址 https://github.com/apple/swift")
    check(skipBad == ExtractedLink(url: "https://github.com/apple/swift", isPureURL: false, displayHost: "github.com"))

    let nestedScheme = ClipboardLinkExtractor.extract("http://https://b23.tv/real999")
    check(nestedScheme == ExtractedLink(url: "https://b23.tv/real999", isPureURL: false, displayHost: "b23.tv"))
}

// 10.4 Pure URL detection, whitespace trimming, scheme casing, IP/localhost, shortSummary
do {
    let pure = ClipboardLinkExtractor.extract("  https://b23.tv/xyz789 \n\t ")
    check(pure == ExtractedLink(url: "https://b23.tv/xyz789", isPureURL: true, displayHost: "b23.tv"))
    check(pure?.shortSummary(maxChars: 22) == "b23.tv/xyz789")

    let upperScheme = ClipboardLinkExtractor.extract("HTTPS://WWW.Example.com/")
    check(upperScheme == ExtractedLink(url: "https://WWW.Example.com/", isPureURL: true, displayHost: "example.com"))
    check(upperScheme?.shortSummary(maxChars: 22) == "Example.com")

    let longSummary = ExtractedLink(url: "https://www.github.com/apple/swift-evolution/blob/main/README.md",
                                    isPureURL: true,
                                    displayHost: "github.com").shortSummary(maxChars: 20)
    check(longSummary == "github.com/apple/sw…")

    let ipv4 = ClipboardLinkExtractor.extract("本地服务 http://192.168.1.10:8080/status")
    check(ipv4 == ExtractedLink(url: "http://192.168.1.10:8080/status", isPureURL: false, displayHost: "192.168.1.10"))

    let ipv6 = ClipboardLinkExtractor.extract("http://[::1]:8080/health")
    check(ipv6?.url == "http://[::1]:8080/health" && ipv6?.isPureURL == true)

    let local = ClipboardLinkExtractor.extract("http://localhost:3000/api")
    check(local == ExtractedLink(url: "http://localhost:3000/api", isPureURL: true, displayHost: "localhost"))
}

// 10.5 Rejection of non-HTTP schemes, bare domains, plain text, malformed hosts
do {
    let rejected: [String] = [
        "",
        "   \n\t  ",
        "这是一段普通的中文分享文案，没有任何链接",
        "123456",
        "javascript:alert(1)",
        "JAVASCRIPT:window.open('https://evil.com')",
        "vbscript:msgbox(1)",
        "data:text/html,<a href='https://evil.com'>x</a>",
        "file:///Users/test/secret.txt",
        "file:///http://example.com/a",
        "ftp://example.com/archive.zip",
        "mailto:test@example.com",
        "example.com/path/to/page",
        "www.bilibili.com/video/BV1xx",
        "foohttp://example.com/test",
        "myhttps://example.com/test",
        "http://",
        "https://",
        "http://localhost-invalid",
        "https://.example.com",
        "https://example..com",
        "https://example.c",
        "http://999.999.999.999/test"
    ]
    for sample in rejected {
        check(ClipboardLinkExtractor.extract(sample) == nil)
    }
}

// 10.6 Overlong text boundary (> 256 KiB)
do {
    let padding = String(repeating: "测", count: 100_000) // 300,000 UTF-8 bytes (> 256 KiB)
    check(ClipboardLinkExtractor.extract(padding) == nil)

    let headLink = "分享：https://b23.tv/head01 " + padding
    let gotHead = ClipboardLinkExtractor.extract(headLink)
    check(gotHead == ExtractedLink(url: "https://b23.tv/head01", isPureURL: false, displayHost: "b23.tv"))
}
print("ClipboardLinkExtractor tests passed")

// MARK: - 11. SupplementaryLexicon: Text Replacement, Contacts, Security, Caps & Chinese/English Merge

do {
    let lex = SupplementaryLexicon(items: [
        // Category 1: System Text Replacement shortcuts
        LexiconItem(userInput: "yx", documentText: "evlic@example.com"),
        LexiconItem(userInput: "yxdz", documentText: "北京市朝阳区建国路88号"),
        LexiconItem(userInput: "yxgz", documentText: "work@company.com"),
        LexiconItem(userInput: "yx3", documentText: "third@company.com"),
        LexiconItem(userInput: "dz", documentText: "北京市朝阳区建国路88号"),
        LexiconItem(userInput: "omw", documentText: "On my way!"),
        LexiconItem(userInput: "omw2", documentText: "On my way soon!"),
        LexiconItem(userInput: "omw3", documentText: "On my way home!"),
        LexiconItem(userInput: "nh", documentText: "你好"),
        LexiconItem(userInput: "nihaoma", documentText: "你好呀最近怎么样"),
        // System-provided mapping for a Chinese contact
        LexiconItem(userInput: "zs", documentText: "张三"),
        // Category 2: Contacts / system supplementary words
        LexiconItem(userInput: "evlic", documentText: "evlic"),
        LexiconItem(userInput: "Evlic", documentText: "Evlic"),
        LexiconItem(userInput: "TensorRT", documentText: "TensorRT"),
        LexiconItem(userInput: "O'Brien", documentText: "O'Brien"),
        // Pure Chinese contact (same userInput & documentText) - must NOT fabricate fake pinyin
        LexiconItem(userInput: "李四", documentText: "李四"),
        // Duplicate text replacement (different userInput casing) - must deduplicate
        LexiconItem(userInput: "YX", documentText: "evlic@example.com")
    ])

    // 11.1 Exact Text Replacement (case-insensitive) & prefix cap (max 2)
    let yxLower = lex.match("yx")
    check(yxLower.exactReplacements == ["evlic@example.com"])
    check(yxLower.prefixReplacements.count == 2)
    check(yxLower.prefixReplacements == ["third@company.com", "北京市朝阳区建国路88号"])
    let yxUpper = lex.match("YX")
    check(yxUpper == yxLower)

    let omwMixed = lex.match("OmW")
    check(omwMixed.exactReplacements == ["On my way!"])
    check(omwMixed.prefixReplacements == ["On my way soon!", "On my way home!"])

    let dzHit = lex.match("dz")
    check(dzHit.exactReplacements == ["北京市朝阳区建国路88号"])

    // Prefix matching requires >= 2 chars (1-char input must not spam prefixes)
    let singleChar = lex.match("y")
    check(singleChar.exactReplacements.isEmpty && singleChar.prefixReplacements.isEmpty && singleChar.supplementaryWords.isEmpty)

    let omPrefix = lex.match("om")
    check(omPrefix.exactReplacements.isEmpty)
    check(omPrefix.prefixReplacements == ["On my way!", "On my way soon!"])

    // 11.2 Contacts / ASCII supplementary words & no fake pinyin for pure CJK contacts
    let evlHit = lex.match("evl")
    check(evlHit.supplementaryWords == ["Evlic"]) // prefers cased "Evlic" over lowercase "evlic"
    let evlicHit = lex.match("evlic")
    check(evlicHit.supplementaryWords == ["Evlic"])
    let tensorHit = lex.match("tens")
    check(tensorHit.supplementaryWords == ["TensorRT"])
    // Pure Chinese contact "李四" must not produce fabricated pinyin hits
    check(lex.match("ls").isEmpty)
    check(lex.match("lisi").isEmpty)
    // System-provided mapping "zs -> 张三" hits via userInput index
    check(lex.match("zs").exactReplacements == ["张三"])

    // 11.3 English suggestion merging (pinned exact replacement, prefix, contacts, dedup)
    let enOMW = lex.mergeEnglishSuggestions(word: "omw", baseSuggestions: ["own", "On my way!", "owe"], limit: 3)
    check(enOMW == ["On my way!", "On my way soon!", "On my way home!"])
    let enOMWUpper = lex.mergeEnglishSuggestions(word: "OMW", baseSuggestions: ["OWN"], limit: 3)
    check(enOMWUpper == ["On my way!", "On my way soon!", "On my way home!"])
    // Exact replacement with base suggestions deduplication (no competing prefix shortcuts)
    let enDZDedup = lex.mergeEnglishSuggestions(word: "dz", baseSuggestions: ["北京市朝阳区建国路88号", "dozen", "doze"], limit: 3)
    check(enDZDedup == ["北京市朝阳区建国路88号", "dozen", "doze"])
    let enYX = lex.mergeEnglishSuggestions(word: "yx", baseSuggestions: [], limit: 3)
    check(enYX == ["evlic@example.com", "third@company.com", "北京市朝阳区建国路88号"])
    let enContactExact = lex.mergeEnglishSuggestions(word: "evlic", baseSuggestions: ["evils", "evict"], limit: 3)
    check(enContactExact == ["Evlic", "evils", "evict"])
    // When user already typed exact cased "Evlic", don't suggest "Evlic" again
    let enContactSameCase = lex.mergeEnglishSuggestions(word: "Evlic", baseSuggestions: ["evils"], limit: 3)
    check(enContactSameCase == ["evils"])
    let enContactPrefix = lex.mergeEnglishSuggestions(word: "evl", baseSuggestions: ["evening", "event"], limit: 3)
    check(enContactPrefix == ["evening", "Evlic", "event"])
    let enContactOnly = lex.mergeEnglishSuggestions(word: "tens", baseSuggestions: [], limit: 3)
    check(enContactOnly == ["TensorRT"])

    // 11.4 Chinese composing merge: exact replacement pinned to #0, dedup, consumed == raw.count, Space commits
    let nhDecoded = try decoder.decode("nh", generation: 11)
    check(nhDecoded.contains { $0.text == "你好" })
    let nhMerged = lex.mergeChineseCandidates(raw: "nh", decoded: nhDecoded, generation: 11)
    check(nhMerged.first?.text == "你好" && nhMerged.first?.consumed == 2)
    // Must not duplicate "你好"
    check(nhMerged.filter { $0.text == "你好" }.count == 1)

    // Exact shortcut overrides pinyin candidates at slot 0 and commits full replacement on Space
    var lexSession = PinyinSession()
    _ = lexSession.send(.type("y"))
    _ = lexSession.send(.type("x"))
    let yxDecoded = try decoder.decode(lexSession.raw, generation: lexSession.generation)
    let yxMerged = lex.mergeChineseCandidates(raw: lexSession.raw, decoded: yxDecoded, generation: lexSession.generation, secure: lexSession.secure)
    check(yxMerged.first?.text == "evlic@example.com")
    check(yxMerged.first?.consumed == lexSession.raw.count)
    lexSession.receive(yxMerged, generation: lexSession.generation)
    check(lexSession.candidates.first?.text == "evlic@example.com")
    check(lexSession.send(.space) == [.insert("evlic@example.com")])

    // Prefix-only replacement does not hijack Space when a whole Chinese word exists ("nihao" -> "你好" stays #0)
    let nihaoDecoded = try decoder.decode("nihao", generation: 12)
    let nihaoMerged = lex.mergeChineseCandidates(raw: "nihao", decoded: nihaoDecoded, generation: 12)
    check(nihaoMerged.first?.text == "你好")
    check(nihaoMerged.count >= 2 && nihaoMerged[1].text == "你好呀最近怎么样" && nihaoMerged[1].consumed == 5)

    // Non-pinyin Latin prefix ("om") promotes prefix replacement ahead of raw fallback
    let omDecoded = try decoder.decode("om", generation: 13)
    let omMerged = lex.mergeChineseCandidates(raw: "om", decoded: omDecoded, generation: 13)
    check(omMerged.first?.text == "On my way!" && omMerged.first?.consumed == 2)

    // Mixed zh-en contact completion in Chinese composing mode ("evlic" -> "Evlic" at #0, consumed == 5)
    let evlicDecoded = try decoder.decode("evlic", generation: 14)
    let evlicMerged = lex.mergeChineseCandidates(raw: "evlic", decoded: evlicDecoded, generation: 14)
    check(evlicMerged.first?.text == "Evlic" && evlicMerged.first?.consumed == 5)

    // Composing with prior selected segment + shortcut commits combined text
    var comboSession = PinyinSession()
    for c in "niyx" { _ = comboSession.send(.type(String(c))) }
    comboSession.receive(try decoder.decode(comboSession.raw, generation: comboSession.generation), generation: comboSession.generation)
    let pickNi = comboSession.visible.firstIndex { $0.text == "你" && $0.consumed == 2 }!
    _ = comboSession.send(.pick(pickNi)) // selected == "你", raw == "yx"
    check(comboSession.selected == "你" && comboSession.raw == "yx")
    let tailDecoded = try decoder.decode(comboSession.raw, generation: comboSession.generation)
    let tailMerged = lex.mergeChineseCandidates(raw: comboSession.raw, decoded: tailDecoded, generation: comboSession.generation)
    comboSession.receive(tailMerged, generation: comboSession.generation)
    check(comboSession.send(.space) == [.insert("你evlic@example.com")])

    // 11.5 Security (secure == true) MUST NEVER return any lexicon candidates
    check(lex.match("yx", secure: true).isEmpty)
    check(lex.match("omw", secure: true).isEmpty)
    check(lex.match("evl", secure: true).isEmpty)
    let secureChinese = lex.mergeChineseCandidates(raw: "yx", decoded: yxDecoded, generation: 20, secure: true)
    check(secureChinese.map(\.text) == yxDecoded.map(\.text))
    check(!secureChinese.contains { $0.text == "evlic@example.com" })
    let secureEnglish = lex.mergeEnglishSuggestions(word: "yx", baseSuggestions: ["yes"], limit: 3, secure: true)
    check(secureEnglish == ["yes"])
    check(lex.mergeEnglishSuggestions(word: "yx", baseSuggestions: [], limit: 3, secure: true).isEmpty)

    // 11.6 Empty, whitespace, control-char, and > 256-byte abnormal entries are filtered
    let over256 = String(repeating: "a", count: 257)
    let exact256 = String(repeating: "b", count: 256)
    let dirty = SupplementaryLexicon(items: [
        LexiconItem(userInput: "", documentText: "empty"),
        LexiconItem(userInput: "   ", documentText: "spaces"),
        LexiconItem(userInput: "ok", documentText: ""),
        LexiconItem(userInput: "ok2", documentText: "  \n\t "),
        LexiconItem(userInput: "bad\nkey", documentText: "newline"),
        LexiconItem(userInput: "bad\0key", documentText: "nul"),
        LexiconItem(userInput: "nuldoc", documentText: "abc\0def"),
        LexiconItem(userInput: over256, documentText: "short"),
        LexiconItem(userInput: "longdoc", documentText: over256),
        LexiconItem(userInput: "edge256", documentText: exact256)
    ])
    check(dirty.count == 1 && dirty.replacementCount == 1 && dirty.wordCount == 0)
    check(dirty.match("").isEmpty)
    check(dirty.match("   ").isEmpty)
    check(dirty.match(over256).isEmpty)
    check(dirty.match("longdoc").isEmpty)
    check(dirty.match("edge256").exactReplacements == [exact256])

    // 11.7 Memory cap protection (<= 2,000 entries) & Text Replacement priority over huge contacts list
    var hugeItems = [LexiconItem]()
    for i in 0..<2_500 {
        let name = String(format: "Contact%04d", i)
        hugeItems.append(LexiconItem(userInput: name, documentText: name))
    }
    hugeItems.append(LexiconItem(userInput: "myShortcut", documentText: "preserved@example.com"))
    let capped = SupplementaryLexicon(items: hugeItems)
    check(capped.count == SupplementaryLexicon.maxEntries)
    check(capped.replacementCount == 1)
    check(capped.wordCount == SupplementaryLexicon.maxEntries - 1)
    // Replacement placed after 2,500 contacts is still preserved!
    check(capped.match("myshortcut").exactReplacements == ["preserved@example.com"])

    // Also cap when replacements themselves exceed 2,000
    let manyReplacements = (0..<2_300).map { i in
        LexiconItem(userInput: "k\(i)", documentText: "val\(i)")
    }
    let cappedReps = SupplementaryLexicon(items: manyReplacements)
    check(cappedReps.count == SupplementaryLexicon.maxEntries)
    check(cappedReps.replacementCount == SupplementaryLexicon.maxEntries)
    check(cappedReps.wordCount == 0)
    check(cappedReps.match("k0").exactReplacements == ["val0"])
    check(cappedReps.match("k2299").isEmpty)

    // 11.8 Common Phrases extraction for drawer UI (Text Replacements only, zero Contacts, secure-safe)
    let phrases = lex.commonPhrases(limit: 50, secure: false)
    check(phrases.contains(LexiconPhrase(shortcut: "yx", text: "evlic@example.com")))
    check(phrases.contains(LexiconPhrase(shortcut: "dz", text: "北京市朝阳区建国路88号")))
    check(phrases.contains(LexiconPhrase(shortcut: "omw", text: "On my way!")))
    // Contacts (userInput == documentText) must not pollute common phrases list
    check(!phrases.contains { $0.text == "Evlic" || $0.text == "TensorRT" || $0.text == "李四" })
    check(lex.commonPhrases(limit: 2, secure: false).count == 2)
    check(lex.commonPhrases(limit: 50, secure: true).isEmpty)
}
print("SupplementaryLexicon tests passed")

// MARK: - 12. KeyboardLayoutSpec (v3 Language-Aware Punctuation, Swipe-Up, English Typing Feel & One-Handed)

do {
    // 12.1 Language-aware 123 & #+= rows
    check(KeyboardLayoutSpec.numberRows(chinese: true).map { $0.joined() } == [
        "1234567890",
        "-/：；（）￥@“”",
        "，。？！、"
    ])
    check(KeyboardLayoutSpec.numberRows(chinese: false).map { $0.joined() } == [
        "1234567890",
        "-/:;()$&@\"",
        ".,?!'"
    ])
    let zhSym = KeyboardLayoutSpec.symbolRows(chinese: true)
    check(zhSym.map { $0.joined() } == [
        "[]{}#%^*+=",
        "_\\|~<>€£¥•",
        "《》【】「」……—·"
    ])
    check(zhSym[2].contains("……"))
    check(KeyboardLayoutSpec.symbolRows(chinese: false).map { $0.joined() } == [
        "[]{}#%^*+=",
        "_\\|~<>€£¥•",
        ".,?!'"
    ])

    // 12.2 Compound punctuation key tap vs swipe-up (dy <= -16pt) + hysteresis
    check(KeyboardLayoutSpec.resolveCompoundPunctuation(chinese: true, dy: 0) == ("，", false))
    check(KeyboardLayoutSpec.resolveCompoundPunctuation(chinese: true, dy: -15.9) == ("，", false))
    check(KeyboardLayoutSpec.resolveCompoundPunctuation(chinese: true, dy: -16.0) == ("。", true))
    check(KeyboardLayoutSpec.resolveCompoundPunctuation(chinese: true, dy: -28.0) == ("。", true))
    // Hysteresis keeps secondary active down to -11pt once crossed
    check(KeyboardLayoutSpec.resolveCompoundPunctuation(chinese: true, dy: -12.0, currentlySwiped: true) == ("。", true))
    check(KeyboardLayoutSpec.resolveCompoundPunctuation(chinese: true, dy: -10.5, currentlySwiped: true) == ("，", false))
    check(KeyboardLayoutSpec.resolveCompoundPunctuation(chinese: false, dy: 0) == (",", false))
    check(KeyboardLayoutSpec.resolveCompoundPunctuation(chinese: false, dy: -16.0) == (".", true))

    // Chinese composing + compound period commits #1 candidate + "。"
    var compSession = PinyinSession()
    for c in "nihao" { _ = compSession.send(.type(String(c))) }
    compSession.receive(try decoder.decode(compSession.raw, generation: compSession.generation), generation: compSession.generation)
    check(compSession.send(.type("。")) == [.insert("你好。")])
    // Chinese idle + Shift uppercase letter inserts directly without entering pinyin composing
    check(compSession.enabled && !compSession.composing)
    check(compSession.send(.type("A")) == [.insert("A")])
    check(!compSession.composing)

    // 12.3 English sentence-start auto-capitalization & field exclusions
    check(KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: nil))
    check(KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: ""))
    check(KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: "Hello\n"))
    check(KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: "Hello\r"))
    check(KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: "Hello. "))
    check(KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: "Wow! "))
    check(KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: "Really?  "))
    check(!KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: "Hello"))
    check(!KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: "Hello "))
    check(!KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: "Mr."))
    check(!KeyboardLayoutSpec.shouldAutoCapitalize(beforeInput: "a.b"))

    check(InputFieldProfile().allowsEnglishAutoText)
    check(!InputFieldProfile(keyboardKind: .emailAddress).allowsEnglishAutoText)
    check(!InputFieldProfile(keyboardKind: .url).allowsEnglishAutoText)
    check(!InputFieldProfile(contentKind: .emailAddress).allowsEnglishAutoText)
    check(!InputFieldProfile(contentKind: .url).allowsEnglishAutoText)
    check(!InputFieldProfile(contentKind: .password, isSecure: true).allowsEnglishAutoText)
    check(!InputFieldProfile(contentKind: .username).allowsEnglishAutoText)
    check(!InputFieldProfile(keyboardKind: .numberPad).allowsEnglishAutoText)

    // 12.4 English double-space period (<= 400ms after word/digit + space)
    check(KeyboardLayoutSpec.shouldInsertDoubleSpacePeriod(beforeInput: "hello ", elapsed: 0.18))
    check(KeyboardLayoutSpec.shouldInsertDoubleSpacePeriod(beforeInput: "v3 ", elapsed: 0.40))
    check(!KeyboardLayoutSpec.shouldInsertDoubleSpacePeriod(beforeInput: "hello ", elapsed: 0.41))
    check(!KeyboardLayoutSpec.shouldInsertDoubleSpacePeriod(beforeInput: "hello. ", elapsed: 0.15))
    check(!KeyboardLayoutSpec.shouldInsertDoubleSpacePeriod(beforeInput: "  ", elapsed: 0.15))
    check(!KeyboardLayoutSpec.shouldInsertDoubleSpacePeriod(beforeInput: " ", elapsed: 0.15))
    check(!KeyboardLayoutSpec.shouldInsertDoubleSpacePeriod(beforeInput: "hello", elapsed: 0.15))
    check(!KeyboardLayoutSpec.shouldInsertDoubleSpacePeriod(beforeInput: nil, elapsed: 0.15))

    // 12.5 One-handed mode cycling & geometry (height invariant, landscape auto full-width)
    check(OneHandedMode.off.next == .left)
    check(OneHandedMode.left.next == .right)
    check(OneHandedMode.right.next == .off)
    check(OneHandedMode.left.flipped == .right && OneHandedMode.right.flipped == .left)

    let leftFrames = KeyboardLayoutSpec.oneHandedFrames(containerWidth: 390, containerHeight: 216, mode: .left, isCompactHeight: false)
    check(leftFrames.grid.origin.x == 0 && leftFrames.grid.height == 216)
    check(leftFrames.rail != nil && leftFrames.rail!.minX == leftFrames.grid.maxX && leftFrames.rail!.maxX == 390)

    let rightFrames = KeyboardLayoutSpec.oneHandedFrames(containerWidth: 390, containerHeight: 216, mode: .right, isCompactHeight: false)
    check(rightFrames.rail != nil && rightFrames.rail!.minX == 0 && rightFrames.grid.minX == rightFrames.rail!.maxX && rightFrames.grid.maxX == 390)

    let landscapeFrames = KeyboardLayoutSpec.oneHandedFrames(containerWidth: 844, containerHeight: 160, mode: .left, isCompactHeight: true)
    check(landscapeFrames.grid.width == 844 && landscapeFrames.rail == nil)

    let narrowFrames = KeyboardLayoutSpec.oneHandedFrames(containerWidth: 320, containerHeight: 216, mode: .right, isCompactHeight: false)
    check(narrowFrames.grid.width == 320 && narrowFrames.rail == nil)

    // 12.6 Deduplicated 2x3 Mypeless workbench drawer & waveform glyph specs
    check(DrawerWorkbenchSpec.columns == 3 && DrawerWorkbenchSpec.rows == 2)
    check(DrawerWorkbenchSpec.cards.count == DrawerWorkbenchSpec.columns * DrawerWorkbenchSpec.rows)
    check(Set(DrawerWorkbenchSpec.cards).count == 6)
    check(DrawerWorkbenchSpec.cards == [.clipboard, .phrases, .polish, .oneHanded, .numpad, .hideKeyboard])
    check(DrawerWorkbenchSpec.waveformBarRatios == [0.38, 0.72, 1.0, 0.68, 0.42])

    check(DrawerWorkbenchSpec.clipboardSubtitle(hasFullAccess: false, hasLink: true) == "需完全访问")
    check(DrawerWorkbenchSpec.clipboardSubtitle(hasFullAccess: true, hasLink: true) == "含分享链接")
    check(DrawerWorkbenchSpec.clipboardSubtitle(hasFullAccess: true, hasLink: false) == "点击直贴")
    check(DrawerWorkbenchSpec.phrasesSubtitle(count: 0) == "系统文本替换")
    check(DrawerWorkbenchSpec.phrasesSubtitle(count: 12) == "12 条短语")
    check(OneHandedMode.off.drawerSubtitle == "全宽")
    check(OneHandedMode.left.drawerSubtitle == "左手")
    check(OneHandedMode.right.drawerSubtitle == "右手")
    check(DrawerWorkbenchSpec.numpadSubtitle(active: false) == "3×4 大键")
    check(DrawerWorkbenchSpec.numpadSubtitle(active: true) == "返回字母")

    check(DrawerWorkbenchSpec.hostPillTitle(hasFullAccess: false, hasHosts: true, hostName: "Mac", state: .ready) == "未开启完全访问")
    check(DrawerWorkbenchSpec.hostPillTitle(hasFullAccess: true, hasHosts: false, hostName: nil, state: .offline) == "未配对电脑")
    check(DrawerWorkbenchSpec.hostPillTitle(hasFullAccess: true, hasHosts: true, hostName: "Mac Studio", state: .ready) == "Mac Studio · 在线")
    check(DrawerWorkbenchSpec.hostPillTitle(hasFullAccess: true, hasHosts: true, hostName: "Mac Studio", state: .discovering) == "Mac Studio · 连接中")
    check(DrawerWorkbenchSpec.hostPillTitle(hasFullAccess: true, hasHosts: true, hostName: nil, state: .offline) == "电脑 · 离线")

    // 12.7 KeyboardHeightPreset parsing & 4-tier portrait/landscape/secure layout metrics
    check(KeyboardHeightPreset.defaultPreset == .standard)
    check(KeyboardHeightPreset.allCases == [.compact, .standard, .tall, .extra])
    check(KeyboardHeightPreset.parse(nil) == .standard)
    check(KeyboardHeightPreset.parse("") == .standard)
    check(KeyboardHeightPreset.parse("unknown") == .standard)
    check(KeyboardHeightPreset.parse("compact") == .compact)
    check(KeyboardHeightPreset.parse("standard") == .standard)
    check(KeyboardHeightPreset.parse(" TALL \n") == .tall)
    check(KeyboardHeightPreset.parse("EXTRA") == .extra)

    let portraitExpectations: [(KeyboardHeightPreset, CGFloat, CGFloat, CGFloat, CGFloat)] = [
        (.compact, 2, 44, 216, 262),
        (.standard, 6, 46, 240, 292),
        (.tall, 6, 46, 264, 316),
        (.extra, 6, 46, 288, 340)
    ]
    for (preset, wantTop, wantStrip, wantBody, wantTotal) in portraitExpectations {
        let normal = preset.metrics(isCompactHeight: false, isSecure: false)
        check(normal.topInset == wantTop && normal.stripHeight == wantStrip &&
              normal.bodyHeight == wantBody && normal.totalHeight == wantTotal)
        let secure = preset.metrics(isCompactHeight: false, isSecure: true)
        check(secure.topInset == wantTop && secure.stripHeight == 0 &&
              secure.bodyHeight == wantBody && secure.totalHeight == wantTotal - wantStrip)
    }

    let landscapeExpectations: [(KeyboardHeightPreset, CGFloat, CGFloat, CGFloat, CGFloat)] = [
        (.compact, 0, 36, 162, 198),
        (.standard, 0, 38, 174, 212),
        (.tall, 0, 38, 186, 224),
        (.extra, 0, 38, 198, 236)
    ]
    for (preset, wantTop, wantStrip, wantBody, wantTotal) in landscapeExpectations {
        let normal = preset.metrics(isCompactHeight: true, isSecure: false)
        check(normal.topInset == wantTop && normal.stripHeight == wantStrip &&
              normal.bodyHeight == wantBody && normal.totalHeight == wantTotal)
        let secure = preset.metrics(isCompactHeight: true, isSecure: true)
        check(secure.topInset == wantTop && secure.stripHeight == 0 &&
              secure.bodyHeight == wantBody && secure.totalHeight == wantTotal - wantStrip)
    }
}
print("KeyboardLayoutSpec v3 tests passed")

// MARK: - 13. Inline Marked Text State Machine (Zero Double-Write & Safe Cleanup)

do {
    // Mirrors KeyboardViewController's marked-text contract against a fake host document.
    final class FakeMarkedProxy {
        var docID = UUID()
        var committed = ""
        var marked: String?
        var markedCursorUTF16 = 0
        var unmarkCount = 0
        var clearBeforeInsertViolations = 0
        var crossDocWrites = 0

        func setMarkedText(_ text: String, cursorUTF16: Int, expectedDoc: UUID) {
            if expectedDoc != docID { crossDocWrites += 1 }
            marked = text.isEmpty ? nil : text
            markedCursorUTF16 = cursorUTF16
        }

        func unmarkText(expectedDoc: UUID) {
            if expectedDoc != docID { crossDocWrites += 1 }
            unmarkCount += 1
            if let m = marked {
                committed += m
                marked = nil
            }
        }

        func insertText(_ text: String, expectedDoc: UUID) {
            if expectedDoc != docID { crossDocWrites += 1 }
            if marked != nil { clearBeforeInsertViolations += 1 }
            committed += text
        }

        func deleteBackward(expectedDoc: UUID) {
            if expectedDoc != docID { crossDocWrites += 1 }
            if !committed.isEmpty { committed.removeLast() }
        }
    }

    final class InlineHarness {
        let proxy = FakeMarkedProxy()
        var session = PinyinSession()
        var document: UUID
        var markedTextActive = false
        var lastMarkedText = ""
        let decoder: PinyinDecoder

        init(decoder: PinyinDecoder) {
            self.decoder = decoder
            self.document = proxy.docID
        }

        var sameDocument: Bool { document == proxy.docID }

        func clearMarkedText(commit: Bool) {
            guard markedTextActive else { lastMarkedText = ""; return }
            let text = lastMarkedText
            markedTextActive = false
            lastMarkedText = ""
            guard sameDocument else { return }
            proxy.setMarkedText("", cursorUTF16: 0, expectedDoc: document)
            proxy.unmarkText(expectedDoc: document)
            if commit && !text.isEmpty {
                proxy.insertText(text, expectedDoc: document)
            }
        }

        func syncMarkedText() {
            if session.composing && !session.secure && session.enabled {
                let preedit = session.preedit
                guard !preedit.isEmpty else { clearMarkedText(commit: false); return }
                if !markedTextActive || lastMarkedText != preedit {
                    let cursor = (preedit as NSString).length
                    proxy.setMarkedText(preedit, cursorUTF16: cursor, expectedDoc: document)
                    markedTextActive = true
                    lastMarkedText = preedit
                }
            } else if markedTextActive {
                clearMarkedText(commit: false)
            }
        }

        func send(_ event: PinyinSession.Event, decodeNow: Bool = true) throws {
            let actions = session.send(event)
            for action in actions {
                switch action {
                case .insert(let text):
                    if markedTextActive { clearMarkedText(commit: false) }
                    proxy.insertText(text, expectedDoc: document)
                case .delete:
                    if markedTextActive { clearMarkedText(commit: false) }
                    proxy.deleteBackward(expectedDoc: document)
                case .limit: break
                }
            }
            syncMarkedText()
            if decodeNow && session.enabled && session.composing {
                session.receive(try decoder.decode(session.raw, previous: session.previous, generation: session.generation),
                                generation: session.generation)
            }
        }

        func beginVoice() -> Bool {
            guard session.beginVoice(commit: { text in
                if self.markedTextActive { self.clearMarkedText(commit: false) }
                self.proxy.insertText(text, expectedDoc: self.document)
                return true
            }) else { return false }
            if markedTextActive { clearMarkedText(commit: false) }
            return true
        }

        func switchToNewField() {
            proxy.docID = UUID()
            // Never touch the new document; only clear local flags.
            clearMarkedText(commit: false)
            _ = session.send(.reset)
            document = proxy.docID
        }
    }

    let h = InlineHarness(decoder: decoder)

    // 1) Progressive composing + partial pick ("你 hao") + UTF-16 cursor + undo + backspace to empty
    for ch in "nihao" { try h.send(.type(String(ch))) }
    check(h.markedTextActive && h.lastMarkedText == "ni hao" && h.proxy.marked == "ni hao" && h.proxy.markedCursorUTF16 == 6)
    check(h.proxy.committed.isEmpty)

    let niIdx = h.session.candidates.firstIndex { $0.text == "你" && $0.consumed == 2 }!
    try h.send(.pickCandidate(niIdx))
    check(h.markedTextActive && h.lastMarkedText == "你 hao" && h.proxy.marked == "你 hao" && h.proxy.markedCursorUTF16 == 5)

    try h.send(.delete) // undo "你" -> "ni hao"
    check(h.markedTextActive && h.lastMarkedText == "ni hao" && h.proxy.marked == "ni hao")
    for _ in 0..<5 { try h.send(.delete) } // backspace to empty
    check(!h.markedTextActive && h.lastMarkedText.isEmpty && h.proxy.marked == nil && h.proxy.committed.isEmpty)

    // 2) Candidate pick, space, enter, punctuation, toggle, numbers: zero double-write
    for ch in "nihao" { try h.send(.type(String(ch))) }
    try h.send(.space)
    check(!h.markedTextActive && h.proxy.marked == nil && h.proxy.committed == "你好")

    for ch in "nihao" { try h.send(.type(String(ch))) }
    try h.send(.type("，"))
    check(!h.markedTextActive && h.proxy.marked == nil && h.proxy.committed == "你好你好，")

    for ch in "nihao" { try h.send(.type(String(ch))) }
    try h.send(.enter)
    check(!h.markedTextActive && h.proxy.marked == nil && h.proxy.committed == "你好你好，nihao")

    // 3) beginVoice commits preedit once without double-write
    for ch in "ni" { try h.send(.type(String(ch))) }
    check(h.markedTextActive && h.proxy.marked == "ni")
    check(h.beginVoice())
    check(!h.markedTextActive && h.proxy.marked == nil && h.proxy.committed == "你好你好，nihaoni")
    _ = h.session.send(.reset)

    // 4) Switching to a new field never writes clear/unmark into the new document
    for ch in "beij" { try h.send(.type(String(ch))) }
    check(h.markedTextActive && h.proxy.marked == "bei j")
    h.switchToNewField()
    check(!h.markedTextActive && h.lastMarkedText.isEmpty && h.proxy.crossDocWrites == 0)
    check(h.proxy.clearBeforeInsertViolations == 0)

    // 5) Syllable-spaced markedText commit & raw Enter commit (zero double-write, zero leftover)
    let h2 = InlineHarness(decoder: decoder)
    for ch in "fansile" { try h2.send(.type(String(ch)), decodeNow: false) }
    check(h2.markedTextActive && h2.lastMarkedText == "fan si le" && h2.proxy.marked == "fan si le")
    try h2.send(.enter, decodeNow: false)
    check(!h2.markedTextActive && h2.proxy.marked == nil && h2.proxy.committed == "fansile")

    for ch in "iphone" { try h2.send(.type(String(ch)), decodeNow: false) }
    check(h2.markedTextActive && h2.lastMarkedText == "iphone" && h2.proxy.marked == "iphone")
    try h2.send(.enter, decodeNow: false)
    check(!h2.markedTextActive && h2.proxy.marked == nil && h2.proxy.committed == "fansileiphone")

    for ch in "beijingdaxue" { try h2.send(.type(String(ch))) }
    check(h2.markedTextActive && h2.proxy.marked == "bei jing da xue")
    try h2.send(.space)
    check(!h2.markedTextActive && h2.proxy.marked == nil && h2.proxy.committed == "fansileiphone北京大学")
    check(h2.proxy.clearBeforeInsertViolations == 0)
}
print("Inline marked text state machine tests passed")

// MARK: - 14. TopStripStateMachine Animation Race & Self-Healing + Quick Voice Visibility

do {
    // Simulated UIView slot table driven by TopStripStateMachine
    final class FakeSlotView {
        var isHidden: Bool
        var alpha: CGFloat
        init(isHidden: Bool, alpha: CGFloat) {
            self.isHidden = isHidden
            self.alpha = alpha
        }
    }

    var sm = TopStripStateMachine()
    var stripHidden = false
    var views: [TopStripSlot: FakeSlotView] = [:]
    for slot in TopStripSlot.allCases {
        views[slot] = FakeSlotView(isHidden: slot != .idle, alpha: slot == .idle ? 1 : 0)
    }

    func apply(_ tx: TopStripModeTransition) -> (() -> Void)? {
        if tx.isStripHidden {
            stripHidden = true
            return nil
        }
        stripHidden = false
        if tx.animated {
            for slot in TopStripSlot.allCases {
                let v = views[slot]!
                let visible = tx.visibleSlots.contains(slot)
                if visible && v.isHidden {
                    v.alpha = 0
                    v.isHidden = false
                }
                v.alpha = visible ? 1 : 0
            }
            let gen = tx.generation
            return {
                guard let toHide = sm.finishModeAnimation(generation: gen) else { return }
                for slot in toHide {
                    views[slot]!.isHidden = true
                }
            }
        } else {
            for slot in TopStripSlot.allCases {
                let v = views[slot]!
                let visible = tx.visibleSlots.contains(slot)
                v.isHidden = !visible
                v.alpha = visible ? 1 : 0
            }
            return nil
        }
    }

    func snapshot() -> [TopStripSlot: TopStripSlotObservation] {
        var out = [TopStripSlot: TopStripSlotObservation]()
        for (slot, v) in views {
            out[slot] = TopStripSlotObservation(isHidden: v.isHidden, alpha: v.alpha)
        }
        return out
    }

    // 14.1 Core P0 regression: rapid idle -> composing -> idle within 140ms.
    // Old composing completion arrives AFTER switching back to idle and MUST NOT hide idle!
    let staleComposingCompletion = apply(sm.transition(to: .composing, animated: true))
    check(staleComposingCompletion != nil)
    check(sm.mode == .composing && !views[.candidate]!.isHidden)

    let idleCompletion = apply(sm.transition(to: .idle, animated: true))
    check(idleCompletion != nil)
    check(sm.mode == .idle && !views[.idle]!.isHidden && views[.idle]!.alpha == 1)

    // Interrupted composing animation finishes FIRST (the exact P0 bug trigger!)
    staleComposingCompletion?()
    check(!views[.idle]!.isHidden && views[.idle]!.alpha == 1)

    // Current idle animation finishes next
    idleCompletion?()
    check(!views[.idle]!.isHidden && views[.idle]!.alpha == 1)
    check(views[.candidate]!.isHidden)

    // 14.2 High-frequency multi-hop burst with out-of-order delayed completions
    var pendingCompletions = [() -> Void]()
    let burst: [TopStripMode] = [
        .voice, .idle, .textPolishing, .idle,
        .composing, .association, .composing, .idle,
        .englishSuggestions, .idle, .composing, .idle, .association, .idle
    ]
    for next in burst {
        if let done = apply(sm.transition(to: next, animated: true)) {
            pendingCompletions.append(done)
        }
    }
    // Fire all stale completions in reverse order BEFORE the final completion
    let finalDone = pendingCompletions.removeLast()
    for stale in pendingCompletions.reversed() {
        stale()
        check(!views[.idle]!.isHidden && views[.idle]!.alpha == 1)
    }
    finalDone()
    check(sm.mode == .idle && !views[.idle]!.isHidden && views[.idle]!.alpha == 1)
    for slot in TopStripSlot.allCases where slot != .idle {
        check(views[slot]!.isHidden)
    }

    // 14.3 Idempotent self-healing reconcileVisibility() when mode == next
    // Simulate corrupted hidden idleContainer or half-faded alpha
    views[.idle]!.isHidden = true
    views[.idle]!.alpha = 0.0
    let healed1 = sm.reconcileIfNeeded(stripHidden: stripHidden, observations: snapshot())
    check(healed1 != nil && !healed1!.animated && healed1!.visibleSlots == [.idle])
    _ = apply(healed1!)
    check(!views[.idle]!.isHidden && views[.idle]!.alpha == 1)

    views[.idle]!.alpha = 0.45
    let healed2 = sm.reconcileIfNeeded(stripHidden: stripHidden, observations: snapshot())
    check(healed2 != nil)
    _ = apply(healed2!)
    check(!views[.idle]!.isHidden && views[.idle]!.alpha == 1)

    // Healthy state requires zero reconciliation
    check(sm.reconcileIfNeeded(stripHidden: stripHidden, observations: snapshot()) == nil)

    // Hidden transition invalidates in-flight animation
    let beforeHidden = apply(sm.transition(to: .composing, animated: true))
    _ = apply(sm.transition(to: .hidden, animated: false))
    check(stripHidden)
    beforeHidden?() // stale, must be ignored
    check(sm.mode == .hidden && stripHidden)
    _ = apply(sm.transition(to: .idle, animated: false))
    check(!stripHidden && !views[.idle]!.isHidden && views[.idle]!.alpha == 1)

    // 14.4 Polish button rapid true -> false -> true completion race & self-healing
    var polishHidden = true
    var polishAlpha: CGFloat = 0
    let p1 = sm.beginPolishTransition(visible: true, animated: true)
    polishHidden = false; polishAlpha = 1
    let p2 = sm.beginPolishTransition(visible: false, animated: true)
    polishAlpha = 0
    let p3 = sm.beginPolishTransition(visible: true, animated: true)
    polishHidden = false; polishAlpha = 1
    // Stale p2 (hide) completion must return false and NOT hide polish button!
    check(!sm.finishPolishAnimation(generation: p1.generation))
    check(!sm.finishPolishAnimation(generation: p2.generation))
    check(!sm.finishPolishAnimation(generation: p3.generation))
    check(!polishHidden && polishAlpha == 1)
    // Corrupted polish button heals cleanly
    polishHidden = true
    check(sm.needsPolishReconcile(isHidden: polishHidden, alpha: polishAlpha))

    // 14.5 Quick voice button appears ONLY in .association & .englishSuggestions (never .composing)
    let allModes: [TopStripMode] = [
        .hidden, .trackpad, .voice, .textPolishing, .drawer, .candidateExpanded,
        .composing, .association, .englishSuggestions, .clipboard, .autofill, .idle
    ]
    for m in allModes {
        let slots = TopStripStateMachine.visibleSlots(for: m)
        let expectQuickVoice = (m == .association || m == .englishSuggestions)
        check(m.showsQuickVoiceButton == expectQuickVoice)
        check(slots.contains(.quickVoice) == expectQuickVoice)
    }
    check(TopStripStateMachine.visibleSlots(for: .association) == [.candidate, .quickVoice])
    check(TopStripStateMachine.visibleSlots(for: .englishSuggestions) == [.english, .quickVoice])
    check(TopStripStateMachine.visibleSlots(for: .composing) == [.candidate])
    check(TopStripStateMachine.visibleSlots(for: .candidateExpanded) == [.candidate])
}
print("TopStripStateMachine animation race, self-healing & quick voice tests passed")

// MARK: - 15. HostVoiceBridgeSpec Armed Heartbeat & URL Routing Tests

do {
    let now: TimeInterval = 1_760_000_000
    check(HostVoiceBridgeSpec.idleArmTimeoutSeconds == 900)
    check(HostVoiceBridgeSpec.isArmed(payload: [
        "armed": true,
        "armedUntil": now + 900,
        "heartbeat": now - 10
    ], now: now))
    // Expired 15-minute window
    check(!HostVoiceBridgeSpec.isArmed(payload: [
        "armed": true,
        "armedUntil": now - 1,
        "heartbeat": now - 5
    ], now: now))
    // Stale heartbeat (host process suspended/terminated by iOS)
    check(!HostVoiceBridgeSpec.isArmed(payload: [
        "armed": true,
        "armedUntil": now + 600,
        "heartbeat": now - 46
    ], now: now))
    // Explicit disarm or missing payload
    check(!HostVoiceBridgeSpec.isArmed(payload: [
        "armed": false,
        "armedUntil": now + 600,
        "heartbeat": now
    ], now: now))
    check(!HostVoiceBridgeSpec.isArmed(payload: nil, now: now))

    // URL parsing
    check(HostVoiceBridgeSpec.parseArmURL("mypeless-remote://voice-arm") == (true, false))
    check(HostVoiceBridgeSpec.parseArmURL("mypeless-remote-beta://voice-arm") == (true, false))
    check(HostVoiceBridgeSpec.parseArmURL("mypeless-remote://voice-arm?start=1") == (true, true))
    check(HostVoiceBridgeSpec.parseArmURL("mypeless-remote-beta://voice-arm?start=true") == (true, true))
    check(HostVoiceBridgeSpec.parseArmURL("mypeless-remote://voice-arm?start=0") == (true, false))
    check(HostVoiceBridgeSpec.parseArmURL("mypeless-remote://dictate") == (false, false))
    check(HostVoiceBridgeSpec.parseArmURL("https://example.com/voice-arm") == (false, false))

    // Channel-isolated Darwin notification names & 4-tier routing timing specs
    check(HostVoiceBridgeSpec.pingNotification(isBeta: false) == "mypeless.ime.voice.ping")
    check(HostVoiceBridgeSpec.pingNotification(isBeta: true) == "mypeless.ime.voice.ping.beta")
    check(HostVoiceBridgeSpec.startNotification(isBeta: false) == "mypeless.ime.voice.start")
    check(HostVoiceBridgeSpec.stopNotification(isBeta: false) == "mypeless.ime.voice.stop")
    check(HostVoiceBridgeSpec.cancelNotification(isBeta: false) == "mypeless.ime.voice.cancel")
    check(HostVoiceBridgeSpec.stateNotification(isBeta: false) == "mypeless.ime.voice.state")
    check(HostVoiceBridgeSpec.startNotification(isBeta: true) == "mypeless.ime.voice.start.beta")
    check(HostVoiceBridgeSpec.stateNotification(isBeta: true) == "mypeless.ime.voice.state.beta")
    check(HostVoiceBridgeSpec.pingTimeoutSeconds == 0.30)
    check(HostVoiceBridgeSpec.localCaptureWatchdogSeconds == 3.5)
    check(HostVoiceBridgeSpec.autoReturnDelaySeconds == 0.18)

    // Verify 4-tier voice routing + 100% public-API SceneDelegate source capture & URL scheme auto-return wiring
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let kvcSource = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"), encoding: .utf8)
    let remoteSource = try String(contentsOf: iosRoot.appendingPathComponent("RemoteInput.swift"), encoding: .utf8)
    let returnSchemesSource = try String(contentsOf: iosRoot.appendingPathComponent("ReturnAppSchemes.swift"), encoding: .utf8)
    check(kvcSource.contains("import WebKit"))
    check(kvcSource.contains("private func beginLocalCapture()"))
    check(kvcSource.contains("private func probeBackgroundHostApp("))
    check(kvcSource.contains("localCaptureWatchdog"))
    check(kvcSource.contains("capturePage"))
    check(remoteSource.contains("mypeless.ime.voice.ping"))
    check(remoteSource.contains("attemptReturnToPreviousApp"))
    check(remoteSource.contains("ReturnAppSourceCapture.installIfNeeded()"))
    check(remoteSource.contains("ReturnAppSourceCapture.recentSourceBundleID("))
    check(remoteSource.contains("ReturnAppRegistry.resolve("))
    check(remoteSource.contains("ReturnAppSourceCapture.openResolvedApp("))
    check(!remoteSource.contains("UISystemNavigationAction"))
    check(!remoteSource.contains("sendResponseForDestination:"))
    check(!remoteSource.contains("objc_copyClassList"))
    check(!remoteSource.contains("Bundle(for:"))
    check(returnSchemesSource.contains("enum ReturnAppSourceCapture"))
    check(returnSchemesSource.contains("static func installIfNeeded()"))
    check(returnSchemesSource.contains("static func recentResolvedApp("))
    check(returnSchemesSource.contains("context.options.sourceApplication"))
    check(returnSchemesSource.contains("UIApplication.shared.open("))
    check(returnSchemesSource.contains("objc_copyClassNamesForImage"))
    check(returnSchemesSource.contains("objc_lookUpClass"))
    check(!returnSchemesSource.contains("objc_copyClassList"))
    check(!returnSchemesSource.contains("Bundle(for:"))
    check(!returnSchemesSource.contains("UISystemNavigationAction"))
    check(!returnSchemesSource.contains("sendResponseForDestination:"))

    // Verify ReturnAppSchemes.swift registry integrity, public-URL safety guardrails, and bundle lookup
    check(ReturnAppRegistry.allCount == KnownReturnApp.allCases.count && ReturnAppRegistry.allCount >= 200)
    check(ReturnAppRegistry.bundleIDCount >= ReturnAppRegistry.allCount)
    var seenBundleIDs = Set<String>()
    for app in KnownReturnApp.allCases {
        check(!app.bundleIDs.isEmpty)
        check(!app.urlSchemes.isEmpty)
        check(!app.displayName.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
        let urls = ReturnAppRegistry.urls(for: app)
        check(!urls.isEmpty)
        for url in urls {
            let scheme = url.scheme?.lowercased() ?? ""
            check(!scheme.isEmpty && !ReturnAppRegistry.forbiddenSchemes.contains(scheme))
        }
        for rawID in app.bundleIDs {
            let normalized = rawID.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            check(!normalized.isEmpty)
            check(seenBundleIDs.insert(normalized).inserted)
            check(ReturnAppRegistry.resolve(bundleID: rawID) == app)
        }
    }
    check(ReturnAppRegistry.resolve(bundleID: "com.tencent.xin") == .wechat)
    check(ReturnAppRegistry.resolve(bundleID: "  COM.TENCENT.XIN \n") == .wechat)
    check(ReturnAppRegistry.resolve(bundleID: "com.apple.mobilenotes") == .appleNotes)
    check(ReturnAppRegistry.resolve(bundleID: "com.bytedance.ee.lark") == .feishu)
    check(ReturnAppRegistry.resolve(bundleID: "com.tinyspeck.chatlyio") == .slack)
    check(ReturnAppRegistry.resolve(bundleID: "com.apple.mobilesafari") == nil)
    check(ReturnAppRegistry.resolve(bundleID: "com.ybbapp.mypeless.remote") == nil)
    check(ReturnAppRegistry.resolve(bundleID: "com.ybbapp.mypeless.remote.beta") == nil)
    check(ReturnAppRegistry.isExcludedSelfBundleID("com.ybbapp.mypeless.remote"))
    check(ReturnAppRegistry.resolve(bundleID: nil) == nil)
    check(ReturnAppRegistry.resolve(bundleID: "   ") == nil)
}
print("HostVoiceBridgeSpec armed heartbeat & URL routing tests passed")

// MARK: - 16. CandidateBar Expand Button Hit-Zone, Zero Overlap & CandidateScrollView Verification

do {
    // Portrait 390x46 composing with >4 candidates: expand button must be 54pt wide with >=74x66pt hit target
    // and zero overlap against scrollClipView
    check(CandidateBarLayoutSpec.expandButtonWidth == 54)
    check(CandidateBarLayoutSpec.expandTrailingSafeInset == 4)
    let gPortrait = CandidateBarLayoutSpec.compute(
        barWidth: 390, barHeight: 46, leftBackWidth: 0,
        isComposing: true, isExpanded: false, candidateCount: 12, totalChipWidth: 680
    )
    check(gPortrait.showExpandButton)
    check(gPortrait.expandButtonFrame.width == 54 && gPortrait.expandButtonFrame.height == 46)
    check(gPortrait.expandHitRect.width >= 74 && gPortrait.expandHitRect.height >= 66)
    check(gPortrait.scrollClipFrame.maxX <= gPortrait.expandButtonFrame.minX)
    check(!gPortrait.scrollClipFrame.intersects(gPortrait.expandButtonFrame))

    // Zero top dead-zone regression (standard+ height topInset = 6pt):
    // taps at top edge (y=0, y=2, y=5), left of button (x=326..335), and right screen edge (x=389..395)
    // MUST 100% hit expandButton!
    let hitInTopStrip = gPortrait.expandHitRectInTopStrip(topInset: 6)
    check(hitInTopStrip.contains(CGPoint(x: 382, y: 0)))   // very top edge (old 6pt dead zone)
    check(hitInTopStrip.contains(CGPoint(x: 389, y: 2)))   // top-right corner inside old 6pt dead zone
    check(hitInTopStrip.contains(CGPoint(x: 356, y: 5)))   // upper-left above expand arrow
    check(hitInTopStrip.contains(CGPoint(x: 326, y: 28)))  // 10pt left of button frame (minX=336)
    check(hitInTopStrip.contains(CGPoint(x: 389.5, y: 28))) // right screen edge
    check(hitInTopStrip.contains(CGPoint(x: 395, y: 28)))  // right-edge outset tolerance
    check(hitInTopStrip.contains(CGPoint(x: 365, y: 60)))  // lower outset tolerance

    // Compact portrait 390x44 (topInset = 2pt): >=74x66pt hit target
    let gCompactPortrait = CandidateBarLayoutSpec.compute(
        barWidth: 390, barHeight: 44, leftBackWidth: 0,
        isComposing: true, isExpanded: false, candidateCount: 8, totalChipWidth: 420
    )
    check(gCompactPortrait.showExpandButton)
    check(gCompactPortrait.expandHitRect.width >= 74 && gCompactPortrait.expandHitRect.height >= 66)
    check(gCompactPortrait.expandHitRectInTopStrip(topInset: 2).contains(CGPoint(x: 388, y: 0)))

    // Compact landscape 667x36: hitOutset extends vertical target to >=58pt (>=44pt HIG)
    let gLandscape = CandidateBarLayoutSpec.compute(
        barWidth: 667, barHeight: 36, leftBackWidth: 0,
        isComposing: true, isExpanded: false, candidateCount: 8, totalChipWidth: 420
    )
    check(gLandscape.showExpandButton)
    check(gLandscape.expandHitRect.width >= 74 && gLandscape.expandHitRect.height >= 58)
    check(gLandscape.scrollClipFrame.maxX <= gLandscape.expandButtonFrame.minX)

    // Expanded mode keeps collapse button visible & large even with very few candidates
    let gExpanded = CandidateBarLayoutSpec.compute(
        barWidth: 390, barHeight: 46, leftBackWidth: 0,
        isComposing: true, isExpanded: true, candidateCount: 2, totalChipWidth: 100
    )
    check(gExpanded.showExpandButton)
    check(gExpanded.expandButtonFrame.width == 54)
    check(gExpanded.expandHitRect.width >= 74 && gExpanded.expandHitRect.height >= 66)
    check(gExpanded.expandHitRectInTopStrip(topInset: 6).contains(CGPoint(x: 385, y: 1)))

    // Association mode hides expand button so persistent quick-voice button is never crowded
    let gAssoc = CandidateBarLayoutSpec.compute(
        barWidth: 340, barHeight: 46, leftBackWidth: 36,
        isComposing: false, isExpanded: false, candidateCount: 10, totalChipWidth: 500
    )
    check(!gAssoc.showExpandButton)
    check(gAssoc.expandButtonFrame == .zero)

    // Verify CandidateBar.swift & TopStripView.swift implement zero-dead-zone expand routing
    let iosRootDir = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let cbSource = try String(contentsOf: iosRootDir.appendingPathComponent("MypelessKeyboard/CandidateBar.swift"), encoding: .utf8)
    let tsSource = try String(contentsOf: iosRootDir.appendingPathComponent("MypelessKeyboard/TopStripView.swift"), encoding: .utf8)
    check(cbSource.contains("final class CandidateScrollView: UIScrollView"))
    check(cbSource.contains("override func touchesShouldCancel(in view: UIView) -> Bool"))
    check(cbSource.contains("canCancelContentTouches = true"))
    check(cbSource.contains("delaysContentTouches = false"))
    check(cbSource.contains("func hitTestExpandButton("))
    check(tsSource.contains("override func point(inside point: CGPoint, with event: UIEvent?) -> Bool"))
    check(tsSource.contains("override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView?"))
    check(tsSource.contains("candidateBar.hitTestExpandButton("))
    check(!cbSource.contains("0.72"))
    check(!cbSource.contains("UIPasteControl"))
}
print("CandidateBar expand hit-zone, zero-overlap & CandidateScrollView tests passed")

// MARK: - 17. Context Association Extraction, Partial-Pick Continuous Input & Chaining

do {
    // 17.1 documentContextBeforeInput Han tail & 4/3/2/1 longest-match suffix extraction
    check(ContextAssociationSpec.extractHanTail(from: nil) == "")
    check(ContextAssociationSpec.extractHanTail(from: "") == "")
    check(ContextAssociationSpec.extractHanTail(from: "hello ") == "")
    check(ContextAssociationSpec.extractHanTail(from: "北京，") == "")
    check(ContextAssociationSpec.extractHanTail(from: "hello 北京") == "北京")
    check(ContextAssociationSpec.extractHanTail(from: "我觉得今天北京") == "今天北京")
    check(ContextAssociationSpec.suffixQueries(from: "我觉得今天北京") == ["今天北京", "天北京", "北京", "京"])
    check(ContextAssociationSpec.suffixQueries(from: "北京") == ["北京", "京"])

    // 17.2 Cursor reposition behind existing Chinese word triggers assoc & chaining & seamless next-word typing
    let assocData = try AssocPack.encode(entries: [
        (source: "北京", targets: [("大学", 5000), ("时间", 3000)]),
        (source: "大学", targets: [("生", 4000), ("毕业", 2500)]),
        (source: "今天", targets: [("天气", 4500), ("晚上", 4000)])
    ])
    let assocPack = try AssocPack(data: assocData)
    let ctxRows: [Row] = [
        ("今", "jin", "j", 100), ("天", "tian", "t", 100), ("今天", "jintian", "jt", 80000),
        ("晚", "wan", "w", 100), ("上", "shang", "s", 100), ("晚上", "wanshang", "ws", 70000),
        ("北", "bei", "b", 100), ("京", "jing", "j", 100), ("北京", "beijing", "bj", 80000),
        ("大学", "daxue", "dx", 70000), ("生", "sheng", "s", 50000),
        ("天气", "tianqi", "tq", 70000), ("你", "ni", "n", 100), ("好", "hao", "h", 100), ("你好", "nihao", "nh", 80000)
    ]
    let ctxBase = try MPYFile(data: pack(ctxRows), personal: false)
    let ctxDecoder = PinyinDecoder(base: ctxBase, personal: nil, assoc: assocPack)

    // Move cursor after "我觉得北京" -> extracts "觉得北京" -> hits "北京" -> ["大学", "时间"]
    var s = PinyinSession()
    let tail = ContextAssociationSpec.extractHanTail(from: "我觉得北京")
    check(tail == "觉得北京")
    check(s.setContextPrevious(tail))
    let firstAssoc = try ctxDecoder.nextForContext(s.previous, generation: s.generation)
    check(firstAssoc.map(\.text) == ["大学", "时间"])
    s.receive(firstAssoc, generation: s.generation)
    check(!s.composing && s.candidates.count == 2)

    // Pick association "大学" -> inserts "大学", records lastCommit, chains assoc for "大学" -> ["生", "毕业"]
    check(s.send(.pickCandidate(0)) == [.insert("大学")])
    check(s.lastCommit?.text == "大学" && s.lastCommit?.isAssociation == true)
    check(s.previous == "大学")
    let chainedAssoc = try ctxDecoder.nextForContext(s.previous, generation: s.generation)
    check(chainedAssoc.map(\.text) == ["生", "毕业"])
    s.receive(chainedAssoc, generation: s.generation)

    // Immediately start typing next word "nihao" without resetting or dropping first letter!
    for ch in "nihao" {
        check(s.send(.type(String(ch))).isEmpty)
    }
    check(s.composing && s.raw == "nihao")
    s.receive(try ctxDecoder.decode(s.raw, previous: s.previous, generation: s.generation), generation: s.generation)
    check(s.candidates.first?.text == "你好")
    check(s.send(.pickCandidate(0)) == [.insert("你好")])

    // 17.3 Multi-syllable partial pick ("jintianwanshang" -> pick "今天" -> "今天 wan shang" -> pick "晚上" -> "今天晚上")
    for ch in "jintianwanshang" {
        check(s.send(.type(String(ch))).isEmpty)
    }
    check(s.preedit == "jin tian wan shang")
    let longCands = try ctxDecoder.decode(s.raw, previous: s.previous, generation: s.generation)
    s.receive(longCands, generation: s.generation)
    let jtIdx = s.candidates.firstIndex { $0.text == "今天" && $0.consumed == 7 }!
    check(s.send(.pickCandidate(jtIdx)).isEmpty)
    check(s.composing && s.selected == "今天" && s.raw == "wanshang" && s.preedit == "今天 wan shang")
    let remCands = try ctxDecoder.decode(s.raw, previous: s.previous, generation: s.generation)
    s.receive(remCands, generation: s.generation)
    check(s.candidates.first?.text == "晚上")
    check(s.send(.pickCandidate(0)) == [.insert("今天晚上")])
    check(!s.composing && s.previous == "晚上")
    // Immediately type next word "nihao" right after full multi-syllable commit
    for ch in "nihao" { _ = s.send(.type(String(ch))) }
    check(s.composing && s.raw == "nihao")
}
print("Context association, partial-pick & continuous input tests passed")

// MARK: - 18. Fast-Typing Mistouch Guard & Drag-Out Cancel Tests

do {
    let keyBounds = CGRect(x: 0, y: 0, width: 44, height: 54)
    // Edge/top graze on 中/英 within 180ms of letter tap while composing -> suppressed!
    check(TypingMistouchSpec.shouldSuppressBottomSwitchTap(
        pointInKey: CGPoint(x: 5, y: 8), keyBounds: keyBounds, elapsedSinceLastLetter: 0.08, composing: true
    ))
    check(TypingMistouchSpec.shouldSuppressBottomSwitchTap(
        pointInKey: CGPoint(x: 22, y: 10), keyBounds: keyBounds, elapsedSinceLastLetter: 0.12, composing: true
    ))
    // Deliberate centered tap within guard window -> allowed
    check(!TypingMistouchSpec.shouldSuppressBottomSwitchTap(
        pointInKey: CGPoint(x: 22, y: 34), keyBounds: keyBounds, elapsedSinceLastLetter: 0.12, composing: true
    ))
    // Any tap after 180ms guard window -> always allowed
    check(!TypingMistouchSpec.shouldSuppressBottomSwitchTap(
        pointInKey: CGPoint(x: 4, y: 4), keyBounds: keyBounds, elapsedSinceLastLetter: 0.20, composing: true
    ))

    // Drag-out cancel: small micro-slide (<58pt) stays active; large drag (>58pt) or outside bounds cancels
    let gridBounds = CGRect(x: 0, y: 0, width: 390, height: 240)
    check(!TypingMistouchSpec.shouldCancelCharacterByDragOut(
        startPoint: CGPoint(x: 100, y: 100), currentPoint: CGPoint(x: 120, y: 108), keyWidth: 38, gridBounds: gridBounds
    ))
    check(!TypingMistouchSpec.shouldCancelCharacterByDragOut(
        startPoint: CGPoint(x: 100, y: 100), currentPoint: CGPoint(x: 175, y: 100), keyWidth: 38, gridBounds: gridBounds
    ))
    check(TypingMistouchSpec.shouldCancelCharacterByDragOut(
        startPoint: CGPoint(x: 100, y: 20), currentPoint: CGPoint(x: 100, y: -30), keyWidth: 38, gridBounds: gridBounds
    ))
}
print("Fast-typing mistouch guard & drag-out cancel tests passed")

// MARK: - 19. Multi-Syllable Sentence Typo Tolerance (Synthetic)

do {
    let typoRows: [Row] = [
        ("今天", "jintian", "jt", 80000), ("天气", "tianqi", "tq", 70000), ("真好", "zhenhao", "zh", 50000),
        ("我们", "women", "wm", 90000), ("都", "dou", "d", 60000), ("喜欢", "xihuan", "xh", 65000),
        ("这个", "zhege", "zg", 90000), ("时候", "shihou", "sh", 75000), ("四", "si", "s", 20000), ("后", "hou", "h", 20000),
        ("可以", "keyi", "ky", 85000), ("吗", "ma", "m", 60000),
        ("进", "jin", "j", 10000), ("太", "tai", "t", 10000), ("那", "na", "n", 10000),
        ("我", "wo", "w", 40000), ("肯", "ken", "k", 8000), ("去", "qu", "q", 40000),
        ("怎", "zen", "z", 9000), ("好", "hao", "h", 30000),
        ("北京大学", "beijingdaxue", "bjdx", 50000)
    ]
    let typoBase = try MPYFile(data: pack(typoRows), personal: false)
    let typoDecoder = PinyinDecoder(base: typoBase, personal: nil)
    for (query, want) in [
        ("jintaintianqi", "今天天气"),
        ("jintizntianqi", "今天天气"),
        ("jintiantianqizenhao", "今天天气真好"),
        ("jintaintianqizenhao", "今天天气真好"),
        ("womnedouxihuan", "我们都喜欢"),
        ("wommendouxihuan", "我们都喜欢"),
        ("zhegesihou", "这个时候"),
        ("kyeima", "可以吗"),
        ("wokenqu", "我们去"),
        ("bjdx", "北京大学")
    ] {
        let got = try typoDecoder.decode(query, limit: 16)
        check(got.first?.text == want && got.first?.consumed == query.utf8.count)
    }
}
print("Multi-syllable sentence typo tolerance tests passed")

// MARK: - 20. UserLexiconStore End-to-End Learning, Boost, Context Assoc & Sync Tests

do {
    let lexDir = FileManager.default.temporaryDirectory.appendingPathComponent("mypeless-userlex-\(UUID().uuidString)")
    defer { try? FileManager.default.removeItem(at: lexDir) }

    let lexRows: [Row] = [
        ("周末", "zhoumo", "zm", 80000),
        ("录影", "luying", "ly", 85000),
        ("露营", "luying", "ly", 30000),
        ("行陈", "xingchen", "xc", 90000),
        ("星辰", "xingchen", "xc", 10000),
        ("格", "ge", "g", 90000),
        ("阁", "ge", "g", 10000),
        ("愉快", "yukuai", "yk", 50000)
    ]
    let lexBase = try MPYFile(data: pack(lexRows), personal: false)
    let lexAssocData = try AssocPack.encode(entries: [
        (source: "周末", targets: [("愉快", 5000), ("露营", 1000), ("加班", 3000)])
    ])
    let lexAssoc = try AssocPack(data: lexAssocData)
    let lexDecoder = PinyinDecoder(base: lexBase, personal: nil, assoc: lexAssoc)

    // Phase 1: Simulate user composing existing pair ("周末" -> "露营"), multi-segment ("星辰阁"),
    // and an OOV self-coined word ("星野营")
    do {
        let store = UserLexiconStore(root: lexDir)
        var s = PinyinSession()

        func commitWithLearning(_ event: PinyinSession.Event) {
            _ = s.send(event)
            if let committed = s.lastCommit {
                store.recordCommit(
                    text: committed.text,
                    pinyin: committed.keys.isEmpty ? nil : committed.keys,
                    prevContext: committed.previous.isEmpty ? nil : committed.previous,
                    secure: s.secure
                )
            }
        }

        // Repeat "周末" -> "露营" twice so count >= 2 becomes eligible for controller sync
        for _ in 0..<2 {
            for ch in "zhoumo" { _ = s.send(.type(String(ch))) }
            s.receive(try lexDecoder.decode(s.raw, previous: s.previous, generation: s.generation), generation: s.generation)
            commitWithLearning(.pickCandidate(0)) // commits "周末"

            for ch in "luying" { _ = s.send(.type(String(ch))) }
            let rawCands = try lexDecoder.decode(s.raw, previous: s.previous, generation: s.generation)
            let boosted = UserLexiconBridge.apply(store: store, raw: s.raw, candidates: rawCands, generation: s.generation)
            s.receive(boosted, generation: s.generation)
            let campIdx = s.candidates.firstIndex { $0.text == "露营" && $0.consumed == 6 }!
            commitWithLearning(.pickCandidate(campIdx))
            check(s.lastCommit?.text == "露营" && s.lastCommit?.keys == "luying" && s.lastCommit?.previous == "周末")
        }

        // Compose multi-segment word "星辰阁" via partial pick ("星辰" + "阁") twice
        for _ in 0..<2 {
            _ = s.send(.reset)
            for ch in "xingchenge" { _ = s.send(.type(String(ch))) }
            let c1 = try lexDecoder.decode(s.raw, previous: s.previous, generation: s.generation)
            s.receive(c1, generation: s.generation)
            let xcIdx = s.candidates.firstIndex { $0.text == "星辰" && $0.consumed == 8 }!
            commitWithLearning(.pickCandidate(xcIdx))
            check(s.composing && s.selected == "星辰" && s.raw == "ge")
            let c2 = try lexDecoder.decode(s.raw, previous: s.previous, generation: s.generation)
            s.receive(c2, generation: s.generation)
            let geIdx = s.candidates.firstIndex { $0.text == "阁" && $0.consumed == 2 }!
            commitWithLearning(.pickCandidate(geIdx))
            check(s.lastCommit?.text == "星辰阁" && s.lastCommit?.keys == "xingchenge")
        }

        // Record a brand-new OOV self-coined word not constructible from lexBase
        store.recordCommit(text: "星野营", pinyin: "xingyeying", prevContext: nil, secure: false)
        store.recordCommit(text: "星野营", pinyin: "xingyeying", prevContext: nil, secure: false)

        // Secure mode must NEVER persist commits
        store.recordCommit(text: "绝密词", pinyin: "juemici", prevContext: "周末", secure: true)
    }

    // Phase 2: Recreate UserLexiconStore from the same directory to simulate app/extension restart
    let restarted = UserLexiconStore(root: lexDir)

    // 20.1 OOV self-coined word "星野营" is injected from scratch at #1
    let oovRaw = try lexDecoder.decode("xingyeying", previous: "", generation: 10)
    check(!oovRaw.contains { $0.text == "星野营" })
    let oovBoosted = UserLexiconBridge.apply(store: restarted, raw: "xingyeying", candidates: oovRaw, generation: 10)
    check(oovBoosted.first?.text == "星野营" && oovBoosted.first?.consumed == 10)

    // 20.2 Multi-segment composed word "星辰阁" rises above higher-freq "行陈格" at #1 while keeping partial candidates
    let coinedRaw = try lexDecoder.decode("xingchenge", previous: "", generation: 11)
    check(coinedRaw.first?.text == "行陈格")
    let coinedBoosted = UserLexiconBridge.apply(store: restarted, raw: "xingchenge", candidates: coinedRaw, generation: 11)
    check(coinedBoosted.first?.text == "星辰阁" && coinedBoosted.first?.consumed == 10)
    check(coinedBoosted.contains { $0.text == "星辰" && $0.consumed == 8 }) // partial candidates preserved

    // 20.3 Existing word "露营" (lower base freq than "录影") is smoothly boosted to #1
    let campRaw = try lexDecoder.decode("luying", previous: "", generation: 12)
    check(campRaw.first?.text == "录影")
    let campBoosted = UserLexiconBridge.apply(store: restarted, raw: "luying", candidates: campRaw, generation: 12)
    check(campBoosted.first?.text == "露营")
    // Secure fields must never receive learned boosts
    let secureBoosted = UserLexiconBridge.apply(store: restarted, raw: "luying", candidates: campRaw, generation: 12, secure: true)
    check(secureBoosted.first?.text == "录影")
    check(restarted.learnedWords(forPinyin: "juemici", limit: 6).isEmpty)

    // 20.4 Cursor positioned after "明天周末" surfaces learned "露营" at #1 ahead of assoc-zh ("愉快", "加班"), deduplicated
    let tail = ContextAssociationSpec.extractHanTail(from: "明天周末")
    check(tail == "明天周末")
    let learnedAssoc = restarted.associations(after: tail, limit: 16)
    check(learnedAssoc.first == "露营")
    check(!learnedAssoc.contains("绝密词"))
    let mergedAssoc = try lexDecoder.nextForContext(tail, generation: 13, extra: learnedAssoc, limit: 16)
    check(mergedAssoc.map(\.text) == ["露营", "愉快", "加班"])

    // 20.5 Pending sync flow: pendingSyncEntries -> markSynced -> cleared across reload
    let pending = restarted.pendingSyncEntries(limit: 16)
    let pendingTexts = Set(pending.map(\.text))
    check(pendingTexts.contains("露营") && pendingTexts.contains("星辰阁") && pendingTexts.contains("星野营") && !pendingTexts.contains("绝密词"))
    check(pending.first { $0.text == "星辰阁" }?.pinyin == "xingchenge")
    restarted.markSynced(pending)
    check(restarted.pendingSyncEntries(limit: 16).isEmpty)
    let afterSyncRestart = UserLexiconStore(root: lexDir)
    check(afterSyncRestart.pendingSyncEntries(limit: 16).isEmpty)
}
print("UserLexiconStore end-to-end learning, boost, association & sync tests passed")

// MARK: - 21. Scheme B Inline Voice: VoicePopQueue, NDJSON Phases, Skip Polish, Inline MarkedText & Revert-to-Raw

do {
    // 21.1 VoicePopQueue character-by-character stepping, backlog catch-up & non-collapsing revisions
    var q = VoicePopQueue()
    var now: TimeInterval = 100.0
    q.beginListening(now: now)
    check(q.stage == .listening && !q.canSkipPolish && q.displayedText.isEmpty)

    q.updateLiveTranscript("今天天奇", now: now)
    check(q.targetText == "今天天奇" && q.rawText == "今天天奇")
    // Step 1: 1 char pops immediately
    let s1 = q.step(now: now)
    check(s1.changed && q.displayedText == "今" && s1.nextDelay != nil)
    // Calling before nextStepAt does not prematurely pop
    let sEarly = q.step(now: now + 0.01)
    check(!sEarly.changed && q.displayedText == "今" && sEarly.nextDelay != nil)
    // Step 2 & 3 advance one character at a time
    now += s1.nextDelay!
    let s2 = q.step(now: now)
    check(s2.changed && q.displayedText == "今天")
    now += s2.nextDelay!
    let s3 = q.step(now: now)
    check(s3.changed && q.displayedText == "今天天")
    now += s3.nextDelay!
    let s4 = q.step(now: now)
    check(s4.changed && q.displayedText == "今天天奇" && s4.nextDelay == nil)

    // In-place ASR revision ("今天天奇" -> "今天天气真好") MUST NOT collapse displayed length to 0 or 3!
    q.updateLiveTranscript("今天天气真好", now: now)
    check(q.displayedText == "今天天气" && q.displayedText.count == 4 && q.targetText == "今天天气真好")
    let s5 = q.step(now: now)
    check(s5.changed && q.displayedText == "今天天气真")
    now += s5.nextDelay!
    let s6 = q.step(now: now)
    check(s6.changed && q.displayedText == "今天天气真好" && s6.nextDelay == nil)

    // Backlog acceleration: large jump pops multiple chars per step and catches up cleanly
    let longText = String(repeating: "测", count: 80)
    q.enterTranscribing(rawText: longText, now: now)
    let (batchCount, batchDelay) = VoicePopQueue.computePopStep(remaining: 74)
    check(batchCount >= 3 && batchDelay >= 0.030 && batchDelay <= 0.055)

    // Model badge formatting omits provider suffix when narrow budget (e.g. skip-polish visible)
    check(VoicePopQueue.formatModelBadge("GPT-6 Luna · Codex", maxCols: 24) == "✦ GPT-6 Luna · Codex")
    check(VoicePopQueue.formatModelBadge("GPT-6 Luna · Codex", maxCols: 16) == "✦ GPT-6 Luna")
    check(VoicePopQueue.formatModelBadge("openai/gpt-5-mini", maxCols: 14) == "✦ gpt-5-mini")
    check(VoicePopQueue.formatModelBadge("   ", maxCols: 16) == "")

    // 21.2 Polishing phase + skipPolish falls back immediately to rawText, AND NEVER resets 30-char displayed text back to 1 char!
    var skipQ = VoicePopQueue()
    skipQ.beginListening(now: 10.0)
    skipQ.enterTranscribing(rawText: "帮我订明天下午三点的会议室", now: 11.0)
    check(!skipQ.canSkipPolish)
    skipQ.enterPolishing(aiModel: "GPT-6 Luna · Codex", now: 11.5)
    check(skipQ.stage == .polishing && skipQ.canSkipPolish && skipQ.aiModel == "GPT-6 Luna · Codex")
    check(VoicePopQueue.formatPolishingStatus(skipQ.aiModel, maxCols: 16) == "✦ GPT-6 Luna · 润色中")
    check(VoicePopQueue.formatPolishingStatus("", maxCols: 16) == "✦ AI 润色中")
    skipQ.appendPolishDelta("请帮我预订", now: 11.7)
    check(skipQ.canSkipPolish && skipQ.hasPolishedDraft)
    let skipped = skipQ.skipPolish()
    check(skipped == "帮我订明天下午三点的会议室")
    check(skipQ.stage == .done && skipQ.displayedText == "帮我订明天下午三点的会议室" && !skipQ.canSkipPolish)

    // 21.2b Regression: 30-char full recording -> transcribing -> polishing delta("今"), delta("天") -> done
    // displayedText length MUST NEVER collapse from 30 chars down to 1 char and replay from scratch!
    var noResetQ = VoicePopQueue()
    var t: TimeInterval = 200.0
    noResetQ.beginListening(now: t)
    let raw30 = "今天天气很好我想出去走走顺便买杯热咖啡然后回家把代码都写完啦"
    check(raw30.count == 30)
    noResetQ.updateLiveTranscript(raw30, now: t)
    while noResetQ.hasPendingChars {
        let step = noResetQ.step(now: t)
        if let d = step.nextDelay { t += d } else { break }
    }
    check(noResetQ.displayedText == raw30 && noResetQ.displayedText.count == 30)

    // Enter transcribing (nil then revised full raw): zero collapse
    noResetQ.enterTranscribing(rawText: nil, now: t)
    check(noResetQ.displayedText.count == 30)
    noResetQ.enterTranscribing(rawText: raw30, now: t)
    check(noResetQ.displayedText == raw30 && noResetQ.displayedText.count == 30)

    // Enter polishing and receive char-by-char deltas (and HostVoiceBridge full-draft snapshots)
    noResetQ.enterPolishing(aiModel: "GPT-6 Luna · Codex", now: t)
    check(noResetQ.displayedText == raw30 && noResetQ.displayedText.count == 30)
    for chunk in ["今", "天", "天", "气", "很", "好", "，", "我", "想"] {
        t += 0.05
        noResetQ.appendPolishDelta(chunk, now: t)
        _ = noResetQ.step(now: t)
        check(noResetQ.displayedText == raw30 && noResetQ.displayedText.count == 30)
    }
    check(noResetQ.polishedDraft == "今天天气很好，我想")
    noResetQ.updatePolishedDraft("今", now: t + 0.05)
    _ = noResetQ.step(now: t + 0.05)
    check(noResetQ.displayedText == raw30 && noResetQ.displayedText.count == 30)

    // Atomic replacement on done
    let finalPolished = "今天天气很好，我想出去走走，顺便买杯热咖啡，然后回家把代码写完。"
    noResetQ.finish(finalText: finalPolished, rawText: raw30, aiModel: "GPT-6 Luna · Codex")
    check(noResetQ.stage == .done && noResetQ.displayedText == finalPolished)

    // Legacy Mac compatibility: when no live preview / rawText existed, polish deltas still stream into empty field
    var legacyPolishQ = VoicePopQueue()
    legacyPolishQ.beginListening(now: 300.0)
    legacyPolishQ.enterPolishing(aiModel: nil, now: 300.5)
    legacyPolishQ.appendPolishDelta("你好", now: 300.6)
    _ = legacyPolishQ.step(now: 300.6)
    check(!legacyPolishQ.displayedText.isEmpty)

    // HostVoiceBridgeSpec skipPolish Darwin notification channel isolation
    check(HostVoiceBridgeSpec.skipPolishNotification(isBeta: false) == "mypeless.ime.voice.skipPolish")
    check(HostVoiceBridgeSpec.skipPolishNotification(isBeta: true) == "mypeless.ime.voice.skipPolish.beta")

    // 21.3 NDJSON phase parser: full new protocol (chunked across TCP boundaries) + legacy Mac compatibility
    var parser = InlineVoiceNDJSONParser()
    let streamPayload = """
    {"phase":"transcribing","rawText":"明天开会记得带电脑"}\r
    {"phase":"polishing","aiModel":"GPT-6 Luna · Codex"}
    {"delta":"明天开会，"}
    {"delta":"记得带电脑。"}
    {"ok":true,"text":"明天开会，记得带电脑。","rawText":"明天开会记得带电脑","aiModel":"GPT-6 Luna · Codex","polished":true}
    """
    let rawBytes = Data(streamPayload.utf8)
    var collected = [InlineVoiceNDJSONEvent]()
    // Feed in awkward 7-byte slices to verify UTF-8 / line buffering
    var offset = 0
    while offset < rawBytes.count {
        let end = min(rawBytes.count, offset + 7)
        collected.append(contentsOf: parser.feed(rawBytes[offset..<end]))
        offset = end
    }
    collected.append(contentsOf: parser.finish())
    check(!parser.invalid && collected.count == 5)
    check(collected[0] == .phase(name: "transcribing", rawText: "明天开会记得带电脑", aiModel: nil))
    check(collected[1] == .phase(name: "polishing", rawText: nil, aiModel: "GPT-6 Luna · Codex"))
    check(collected[2] == .delta("明天开会，"))
    check(collected[3] == .delta("记得带电脑。"))
    check(collected[4] == .terminal(InlineVoiceNDJSONResult(
        text: "明天开会，记得带电脑。",
        rawText: "明天开会记得带电脑",
        aiModel: "GPT-6 Luna · Codex",
        polished: true
    )))

    // Legacy Mac: delta + ok/finalText (no phase lines, no trailing newline)
    var legacy1 = InlineVoiceNDJSONParser()
    let legacyStream = "{\"delta\":\"你好\"}\n{\"ok\":true,\"finalText\":\"你好！\"}"
    let legacyEvents = legacy1.feed(Data(legacyStream.utf8)) + legacy1.finish()
    check(!legacy1.invalid && legacyEvents.count == 2)
    check(legacyEvents[0] == .delta("你好"))
    check(legacyEvents[1] == .terminal(InlineVoiceNDJSONResult(text: "你好！", rawText: nil, aiModel: nil, polished: false)))

    // Legacy Mac: single JSON object without newline and with only "text"
    var legacy2 = InlineVoiceNDJSONParser()
    let singleEvents = legacy2.feed(Data("{\"ok\":true,\"text\":\"纯原稿\"}".utf8)) + legacy2.finish()
    check(!legacy2.invalid && singleEvents.count == 1)
    check(legacy2.terminalResult == InlineVoiceNDJSONResult(text: "纯原稿", rawText: nil, aiModel: nil, polished: false))

    // 21.4 InlineVoiceEditTracker: setMarkedText streaming -> atomic commit (zero double-write) & cancel (zero residue)
    final class FakeTextProxy {
        var committed = ""
        var marked = ""
        var totalText: String { committed + marked }
        func apply(_ actions: [InlineVoiceProxyAction]) {
            for a in actions {
                switch a {
                case .setMarkedText(let s): marked = s
                case .clearMarkedText: marked = ""
                case .insertText(let s): committed += s
                }
            }
        }
    }

    let docA = UUID()
    let docB = UUID()
    let proxyA = FakeTextProxy()
    proxyA.committed = "前文："

    var tracker = InlineVoiceEditTracker()
    tracker.beginSession(originFingerprint: "fp-A", originDocumentID: docA, isSecure: false, hasSelection: false)
    check(tracker.inlineEligible && !tracker.markedActive)

    // Stream inline marked text step by step
    if let a1 = tracker.updateInlinePreview("你好", isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false) {
        proxyA.apply([a1])
    }
    check(tracker.markedActive && proxyA.marked == "你好" && proxyA.totalText == "前文：你好")
    // Redundant identical text emits nil (no jitter)
    check(tracker.updateInlinePreview("你好", isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false) == nil)
    if let a2 = tracker.updateInlinePreview("你好世界", isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false) {
        proxyA.apply([a2])
    }
    check(tracker.previousMarkedText == "你好" && tracker.lastMarkedText == "你好世界" && proxyA.marked == "你好世界")

    // Self-edit async selectionDidChange within window MUST preserve markedActive & inlineEligible!
    tracker.handleExternalChange(sameDocument: true, matchesOrigin: false, hasSelection: false, withinSelfEditWindow: true)
    check(tracker.markedActive && tracker.inlineEligible)

    // Atomic commit MUST clear markedText BEFORE insertText so there is ZERO double-write!
    let commitOutcome = tracker.commit(finalText: "你好，世界！", isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    guard case .committedInline(let commitActions) = commitOutcome else {
        fatalError("Expected committedInline")
    }
    check(commitActions == [.clearMarkedText, .insertText("你好，世界！")])
    proxyA.apply(commitActions)
    check(proxyA.marked.isEmpty && proxyA.committed == "前文：你好，世界！" && proxyA.totalText == "前文：你好，世界！")
    check(!tracker.markedActive)

    // Cancel clears markedText cleanly with zero residue
    let proxyCancel = FakeTextProxy()
    proxyCancel.committed = "原有"
    var cancelTracker = InlineVoiceEditTracker()
    cancelTracker.beginSession(originFingerprint: "fp-C", originDocumentID: docA, isSecure: false, hasSelection: false)
    if let a = cancelTracker.updateInlinePreview("临时字幕", isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false) {
        proxyCancel.apply([a])
    }
    check(proxyCancel.totalText == "原有临时字幕")
    let cancelActions = cancelTracker.cancel(currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    check(cancelActions == [.clearMarkedText])
    proxyCancel.apply(cancelActions)
    check(proxyCancel.marked.isEmpty && proxyCancel.totalText == "原有")

    // 21.5 Document switch & selection conflict fall back to recovery bar without touching new field!
    var switchTracker = InlineVoiceEditTracker()
    switchTracker.beginSession(originFingerprint: "fp-A", originDocumentID: docA, isSecure: false, hasSelection: false)
    _ = switchTracker.updateInlinePreview("正在说", isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    check(switchTracker.markedActive)
    // User switches to docB mid-recording: ONLY local markedActive resets; zero proxy writes on docB!
    switchTracker.handleExternalChange(sameDocument: false, matchesOrigin: false, hasSelection: false, withinSelfEditWindow: false)
    check(!switchTracker.markedActive && !switchTracker.inlineEligible)
    check(switchTracker.updateInlinePreview("正在说话", isSecure: false, currentDocumentID: docB, matchesOrigin: false, hasSelection: false) == nil)
    // Cancel on docB returns empty actions (never deletes docB text)
    check(switchTracker.cancel(currentDocumentID: docB, matchesOrigin: false, hasSelection: false).isEmpty)

    // Switching right before commit falls back cleanly to recovery bar
    var commitSwitchTracker = InlineVoiceEditTracker()
    commitSwitchTracker.beginSession(originFingerprint: "fp-A", originDocumentID: docA, isSecure: false, hasSelection: false)
    _ = commitSwitchTracker.updateInlinePreview("草稿", isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    let fallbackOutcome = commitSwitchTracker.commit(finalText: "最终润色稿", isSecure: false, currentDocumentID: docB, matchesOrigin: false, hasSelection: false)
    check(fallbackOutcome == .fallbackRecoveryBar(text: "最终润色稿"))

    // Non-empty selection in same document also falls back to recovery bar
    var selTracker = InlineVoiceEditTracker()
    selTracker.beginSession(originFingerprint: "fp-A", originDocumentID: docA, isSecure: false, hasSelection: true)
    check(!selTracker.inlineEligible)
    let selOutcome = selTracker.commit(finalText: "最终文本", isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: true)
    check(selOutcome == .fallbackRecoveryBar(text: "最终文本"))

    // 21.5b Low-frequency inline preview cadence (decouples 40ms caption pop from host setMarkedText XPC)
    check(InlineVoiceEditTracker.inlinePreviewSyncInterval == 0.70)
    check(InlineVoiceEditTracker.inlinePreviewPunctuationMinInterval == 0.25)

    let proxyCadence = FakeTextProxy()
    var cadenceTracker = InlineVoiceEditTracker()
    cadenceTracker.beginSession(originFingerprint: "fp-cadence", originDocumentID: docA, isSecure: false, hasSelection: false)
    let rapidChars = Array("今天天气真不错我们待会一起去楼下买杯热美式吧谢谢你") // 25 chars without sentence punctuation
    check(rapidChars.count == 25)
    var syncCount = 0
    var syncTimestamps = [TimeInterval]()
    var built = ""
    let baseTime: TimeInterval = 100.0
    for (idx, ch) in rapidChars.enumerated() {
        built.append(ch)
        let now = baseTime + Double(idx) * 0.04 // every 40ms over 1.0s
        if let action = cadenceTracker.updateInlinePreview(
            built,
            now: now,
            force: false,
            isSecure: false,
            currentDocumentID: docA,
            matchesOrigin: true,
            hasSelection: false
        ) {
            proxyCadence.apply([action])
            syncCount += 1
            syncTimestamps.append(now)
        }
    }
    // 25 updates in 1 second MUST compress to <= 3 host setMarkedText writes (first char + ~700ms beat)
    check(syncCount == 2 && syncCount <= 3)
    check(abs(syncTimestamps[0] - 100.0) < 0.001)
    check(abs(syncTimestamps[1] - 100.72) < 0.001)
    check(cadenceTracker.lastMarkedSyncAt == syncTimestamps[1])
    // Tail alignment: after queue catches up at 100.96, remainingInlineSyncDelay reports exact remaining wait (~0.46s)
    let tailWait = cadenceTracker.remainingInlineSyncDelay(for: built, now: 100.96)
    check(tailWait != nil && abs(tailWait! - 0.46) < 0.001)
    // Once tail timer fires at lastMarkedSyncAt + 0.70 (101.42), remaining wait becomes 0 and host catches up cleanly
    check(cadenceTracker.remainingInlineSyncDelay(for: built, now: 101.42) == 0)
    if let tailAction = cadenceTracker.updateInlinePreview(
        built,
        now: 101.42,
        force: false,
        isSecure: false,
        currentDocumentID: docA,
        matchesOrigin: true,
        hasSelection: false
    ) {
        proxyCadence.apply([tailAction])
    }
    check(proxyCadence.marked == built)
    check(cadenceTracker.remainingInlineSyncDelay(for: built, now: 101.42) == nil)

    // Sentence-ending punctuation triggers early sync at >= 250ms (still throttled below 250ms)
    let proxyPunct = FakeTextProxy()
    var punctTracker = InlineVoiceEditTracker()
    punctTracker.beginSession(originFingerprint: "fp-punct", originDocumentID: docA, isSecure: false, hasSelection: false)
    if let p1 = punctTracker.updateInlinePreview("你", now: 200.0, force: false, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false) {
        proxyPunct.apply([p1])
    }
    check(proxyPunct.marked == "你")
    // At +0.20s (< 0.25s), sentence punctuation is still throttled
    check(punctTracker.updateInlinePreview("你好。", now: 200.20, force: false, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false) == nil)
    let punctRemain = punctTracker.remainingInlineSyncDelay(for: "你好。", now: 200.20)
    check(punctRemain != nil && abs(punctRemain! - 0.05) < 0.001)
    // At +0.25s (>= 0.25s), sentence punctuation syncs immediately
    let p2 = punctTracker.updateInlinePreview("你好。", now: 200.25, force: false, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    check(p2 == .setMarkedText("你好。"))
    proxyPunct.apply([p2!])
    // Non-punctuation at +0.30s after 200.25 (elapsed 0.30s) is throttled until 0.70s
    check(punctTracker.updateInlinePreview("你好。我来", now: 200.55, force: false, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false) == nil)
    // English question mark / newline at >= 0.25s also triggers early sync
    let p3 = punctTracker.updateInlinePreview("你好。我来?", now: 200.55, force: false, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    check(p3 == .setMarkedText("你好。我来?"))
    let p4 = punctTracker.updateInlinePreview("你好。我来?\n", now: 200.80, force: false, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    check(p4 == .setMarkedText("你好。我来?\n"))

    // force: true and commitFinal ALWAYS execute immediately (0ms delay), clearing markedText atomically before insertText
    let proxyForce = FakeTextProxy()
    proxyForce.committed = "说："
    var forceTracker = InlineVoiceEditTracker()
    forceTracker.beginSession(originFingerprint: "fp-force", originDocumentID: docA, isSecure: false, hasSelection: false)
    if let f1 = forceTracker.updateInlinePreview("明", now: 300.0, force: false, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false) {
        proxyForce.apply([f1])
    }
    // 0.04s later with force: true (e.g. entering transcribing/polishing with complete rawText) syncs immediately
    let f2 = forceTracker.updateInlinePreview("明天开会记得带电脑", now: 300.04, force: true, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    check(f2 == .setMarkedText("明天开会记得带电脑"))
    proxyForce.apply([f2!])
    check(proxyForce.marked == "明天开会记得带电脑")
    // Identical text with force: true still emits nil (zero redundant XPC write)
    check(forceTracker.updateInlinePreview("明天开会记得带电脑", now: 300.05, force: true, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false) == nil)
    // Immediate atomic commit 0.02s later clears markedText and inserts final text once
    let forceCommit = forceTracker.commit(finalText: "明天开会，记得带电脑。", isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    check(forceCommit == .committedInline(actions: [.clearMarkedText, .insertText("明天开会，记得带电脑。")]))
    if case .committedInline(let actions) = forceCommit {
        proxyForce.apply(actions)
    }
    check(proxyForce.marked.isEmpty && proxyForce.totalText == "说：明天开会，记得带电脑。")

    // Conflicts during the 700ms throttle window MUST still be detected immediately and fall back to recovery bar
    var throttleDocSwitch = InlineVoiceEditTracker()
    throttleDocSwitch.beginSession(originFingerprint: "fp-A", originDocumentID: docA, isSecure: false, hasSelection: false)
    _ = throttleDocSwitch.updateInlinePreview("今", now: 400.0, force: false, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    check(throttleDocSwitch.inlineEligible && throttleDocSwitch.markedActive)
    // Only 0.08s later (inside 0.70s throttle window!), user switches to docB -> immediately drops eligibility
    check(throttleDocSwitch.updateInlinePreview("今天", now: 400.08, force: false, isSecure: false, currentDocumentID: docB, matchesOrigin: false, hasSelection: false) == nil)
    check(!throttleDocSwitch.inlineEligible && !throttleDocSwitch.markedActive)
    check(throttleDocSwitch.commit(finalText: "今天天气不错", isSecure: false, currentDocumentID: docB, matchesOrigin: false, hasSelection: false) == .fallbackRecoveryBar(text: "今天天气不错"))

    var throttleSelConflict = InlineVoiceEditTracker()
    throttleSelConflict.beginSession(originFingerprint: "fp-A", originDocumentID: docA, isSecure: false, hasSelection: false)
    _ = throttleSelConflict.updateInlinePreview("今", now: 410.0, force: false, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: false)
    // Only 0.08s later (inside 0.70s throttle window!), user creates a selection -> immediately drops eligibility
    check(throttleSelConflict.updateInlinePreview("今天", now: 410.08, force: false, isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: true) == nil)
    check(!throttleSelConflict.inlineEligible && !throttleSelConflict.markedActive)
    check(throttleSelConflict.commit(finalText: "今天天气不错", isSecure: false, currentDocumentID: docA, matchesOrigin: true, hasSelection: true) == .fallbackRecoveryBar(text: "今天天气不错"))

    // Verify voice haptics in KeyboardViewController are softened (zero .medium impact left)
    let kvcHapticSrc = try String(
        contentsOf: URL(fileURLWithPath: #filePath)
            .deletingLastPathComponent()
            .deletingLastPathComponent()
            .appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"),
        encoding: .utf8
    )
    check(!kvcHapticSrc.contains("UIImpactFeedbackGenerator(style: .medium)"))
    check(!kvcHapticSrc.contains("UIImpactFeedbackGenerator(style: .light).impactOccurred"))
    check(kvcHapticSrc.contains("fireLightFeedback(intensity: 0.35)"))
    check(kvcHapticSrc.contains("fireLightFeedback(intensity: 0.30)"))

    // 21.6 RevertToRawState ("✦ 已润色 · 用原稿") state machine
    let t0: TimeInterval = 500.0
    // Not created when unpolished, empty raw, or identical to final
    check(RevertToRawState.make(finalText: "你好", rawText: "你好", polished: true, aiModel: "GPT-6 Luna", documentID: docA, now: t0) == nil)
    check(RevertToRawState.make(finalText: "你好！", rawText: "你好", polished: false, aiModel: "GPT-6 Luna", documentID: docA, now: t0) == nil)
    check(RevertToRawState.make(finalText: "你好！", rawText: "", polished: true, aiModel: "GPT-6 Luna", documentID: docA, now: t0) == nil)

    let revert = RevertToRawState.make(finalText: "你好，世界！", rawText: "你好世界", polished: true, aiModel: "GPT-6 Luna", documentID: docA, now: t0)!
    check(!revert.isExpired(now: t0 + 5.9))
    check(revert.isExpired(now: t0 + 6.0))
    // Valid revert within 6s on same doc with matching suffix
    let resolved = revert.resolveRevert(currentDocumentID: docA, beforeInput: "前文你好，世界！", hasSelection: false, now: t0 + 2.0)
    check(resolved?.deleteCount == "你好，世界！".count && resolved?.replacement == "你好世界")
    // Rejects wrong document, active selection, moved cursor, or expired window
    check(revert.resolveRevert(currentDocumentID: docB, beforeInput: "前文你好，世界！", hasSelection: false, now: t0 + 2.0) == nil)
    check(revert.resolveRevert(currentDocumentID: docA, beforeInput: "前文你好，世界！", hasSelection: true, now: t0 + 2.0) == nil)
    check(revert.resolveRevert(currentDocumentID: docA, beforeInput: "已经移动光标", hasSelection: false, now: t0 + 2.0) == nil)
    check(revert.resolveRevert(currentDocumentID: docA, beforeInput: "前文你好，世界！", hasSelection: false, now: t0 + 6.1) == nil)

    // Verify no UIPasteControl introduced anywhere in MypelessKeyboard
    let kbdDir = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
        .appendingPathComponent("MypelessKeyboard")
    let files = try FileManager.default.contentsOfDirectory(at: kbdDir, includingPropertiesForKeys: nil)
    var scrollEdgeCount = 0
    for f in files where f.pathExtension == "swift" {
        let src = try String(contentsOf: f, encoding: .utf8)
        let nonCommentLines = src.split(separator: "\n", omittingEmptySubsequences: false)
            .filter { !$0.trimmingCharacters(in: .whitespaces).hasPrefix("//") }
            .joined(separator: "\n")
        check(!nonCommentLines.contains("UIPasteControl"))
        var searchRange = nonCommentLines.startIndex..<nonCommentLines.endIndex
        while let r = nonCommentLines.range(of: ".disableKeyboardScrollEdgeEffects()", range: searchRange) {
            scrollEdgeCount += 1
            searchRange = r.upperBound..<nonCommentLines.endIndex
        }
    }
    check(scrollEdgeCount == 5)
}
print("Scheme B inline voice (VoicePopQueue, NDJSON phases, skip polish, inline markedText, recovery bar & revert-to-raw) tests passed")

// MARK: - 22. Voice Deck Redesign: Telemetry Parsing, Width-Tier Formatter, CachePct -1 vs 0% & Background Mic Guide

do {
    // 22.1 Full new Mac /api/compute/ping telemetry parsing
    let pingJSON: [String: Any] = [
        "ok": true,
        "aiConfigured": true,
        "stt": "sglang_omni",
        "sttModel": "Qwen3-ASR-1.7B-4bit",
        "sttLabel": "sglang-omni · Qwen3-ASR 1.7B",
        "aiProvider": "Codex",
        "aiModel": "GPT-6 Luna",
        "aiModelFull": "GPT-6 Luna · Codex",
        "aiSessionTurns": 3,
        "aiSessionInputTokens": 4800,
        "aiSessionCachePct": 96,
        "capsulePhase": "idle",
        "capsuleStage": "ready",
        "capsuleStageDetail": "就绪 · 待命",
        "sharedMicActive": true
    ]
    var parsed = VoiceDeckRouteTelemetry.parse(from: pingJSON)
    check(parsed.stt == "sglang_omni")
    check(parsed.sttModel == "Qwen3-ASR-1.7B-4bit")
    check(parsed.sttLabel == "sglang-omni · Qwen3-ASR 1.7B")
    check(parsed.aiConfigured == true)
    check(parsed.aiProvider == "Codex")
    check(parsed.aiModel == "GPT-6 Luna")
    check(parsed.aiModelFull == "GPT-6 Luna · Codex")
    check(parsed.aiSessionTurns == 3)
    check(parsed.aiSessionInputTokens == 4800)
    check(parsed.aiSessionCachePct == 96)
    check(parsed.capsulePhase == "idle")
    check(parsed.capsuleStage == "ready")
    check(parsed.capsuleStageDetail == "就绪 · 待命")
    check(parsed.sharedMicActive == true)

    // Merging NDJSON / shared-dictate preview incremental telemetry updates
    parsed.merge(from: [
        "aiSessionTurns": 4,
        "aiSessionInputTokens": 6200,
        "aiSessionCachePct": 0
    ])
    check(parsed.aiSessionTurns == 4 && parsed.aiSessionInputTokens == 6200 && parsed.aiSessionCachePct == 0)
    check(parsed.sttLabel == "sglang-omni · Qwen3-ASR 1.7B") // preserved across partial patch

    // 22.2 Legacy Mac compatibility (no new telemetry fields; stt/ai fallback; missing cachePct defaults to -1)
    let legacySglang = VoiceDeckRouteTelemetry.parse(from: [
        "ok": true,
        "stt": "sglang_omni",
        "ai": true
    ])
    check(legacySglang.aiConfigured == true)
    check(legacySglang.aiSessionCachePct == -1)
    check(VoiceDeckTelemetryFormatter.formatSTTPill(
        telemetry: legacySglang, hasFullAccess: true, hasHosts: true, isConnected: true, maxCols: 28
    ) == "sglang-omni")
    check(VoiceDeckTelemetryFormatter.formatAIHUD(
        telemetry: legacySglang, isConnected: true, maxCols: 30
    ) == VoiceDeckTelemetryFormatter.AIHUDResult(text: "✦ AI 润色就绪", isActive: true))

    let legacyApple = VoiceDeckRouteTelemetry.parse(from: [
        "ok": true,
        "stt": "apple_speech",
        "aiConfigured": false
    ])
    check(legacyApple.aiConfigured == false && legacyApple.aiSessionCachePct == -1)
    check(VoiceDeckTelemetryFormatter.formatSTTPill(
        telemetry: legacyApple, hasFullAccess: true, hasHosts: true, isConnected: true, maxCols: 28
    ) == "Apple 语音")
    check(VoiceDeckTelemetryFormatter.formatAIHUD(
        telemetry: legacyApple, isConnected: true, maxCols: 30
    ) == VoiceDeckTelemetryFormatter.AIHUDResult(text: "仅转写", isActive: false))

    let legacyMinimal = VoiceDeckRouteTelemetry.parse(from: ["ok": true])
    check(legacyMinimal.aiConfigured == nil && legacyMinimal.aiSessionCachePct == -1)
    check(VoiceDeckTelemetryFormatter.formatSTTPill(
        telemetry: legacyMinimal, hasFullAccess: true, hasHosts: true, isConnected: true, maxCols: 28
    ) == "电脑语音引擎")

    // 22.3 VoiceDeckTelemetryFormatter: AI HUD progressive 4-tier width degradation & cachePct == -1 vs 0%
    let fullHUDTelemetry = VoiceDeckRouteTelemetry.parse(from: pingJSON)
    // Tier 1 (wide): full identity + turns + tokens + cachePct
    let tier1 = VoiceDeckTelemetryFormatter.formatAIHUD(telemetry: fullHUDTelemetry, isConnected: true, maxCols: 44)
    check(tier1 == VoiceDeckTelemetryFormatter.AIHUDResult(text: "✦ GPT-6 Luna · Codex · 3 轮 · 4.8k · 96%", isActive: true))
    // Tier 2 (medium): drops " · Codex", keeps model + turns + tokens + cachePct
    let tier2 = VoiceDeckTelemetryFormatter.formatAIHUD(telemetry: fullHUDTelemetry, isConnected: true, maxCols: 34)
    check(tier2 == VoiceDeckTelemetryFormatter.AIHUDResult(text: "✦ GPT-6 Luna · 3 轮 · 4.8k · 96%", isActive: true))
    // Tier 3 (narrow): keeps model + cachePct
    let tier3 = VoiceDeckTelemetryFormatter.formatAIHUD(telemetry: fullHUDTelemetry, isConnected: true, maxCols: 20)
    check(tier3 == VoiceDeckTelemetryFormatter.AIHUDResult(text: "✦ GPT-6 Luna · 96%", isActive: true))
    // Tier 4 (very narrow): model only
    let tier4 = VoiceDeckTelemetryFormatter.formatAIHUD(telemetry: fullHUDTelemetry, isConnected: true, maxCols: 14)
    check(tier4 == VoiceDeckTelemetryFormatter.AIHUDResult(text: "✦ GPT-6 Luna", isActive: true))

    // Strict distinction: cachePct == -1 (unknown -> OMITTED) vs cachePct == 0 (known -> "0%")
    var unknownCache = fullHUDTelemetry
    unknownCache.aiSessionCachePct = -1
    let unknownHUD = VoiceDeckTelemetryFormatter.formatAIHUD(telemetry: unknownCache, isConnected: true, maxCols: 44)
    check(unknownHUD.text == "✦ GPT-6 Luna · Codex · 3 轮 · 4.8k")
    check(!unknownHUD.text.contains("%"))
    // Narrow with unknown cache falls back to model + turns before model-only
    let unknownNarrow = VoiceDeckTelemetryFormatter.formatAIHUD(telemetry: unknownCache, isConnected: true, maxCols: 20)
    check(unknownNarrow.text == "✦ GPT-6 Luna · 3 轮")

    var zeroCache = fullHUDTelemetry
    zeroCache.aiSessionCachePct = 0
    let zeroHUD = VoiceDeckTelemetryFormatter.formatAIHUD(telemetry: zeroCache, isConnected: true, maxCols: 44)
    check(zeroHUD.text == "✦ GPT-6 Luna · Codex · 3 轮 · 4.8k · 0%")
    let zeroNarrow = VoiceDeckTelemetryFormatter.formatAIHUD(telemetry: zeroCache, isConnected: true, maxCols: 20)
    check(zeroNarrow.text == "✦ GPT-6 Luna · 0%")

    // Token compact formatting
    check(VoiceDeckTelemetryFormatter.formatCompactTokens(0) == "")
    check(VoiceDeckTelemetryFormatter.formatCompactTokens(820) == "820")
    check(VoiceDeckTelemetryFormatter.formatCompactTokens(1000) == "1k")
    check(VoiceDeckTelemetryFormatter.formatCompactTokens(4800) == "4.8k")
    check(VoiceDeckTelemetryFormatter.formatCompactTokens(125_000) == "125k")

    // 22.4 Host pill & STT pill formatting across states and widths
    check(VoiceDeckTelemetryFormatter.formatHostPill(
        hostName: "elo", hasFullAccess: true, hasHosts: true, isConnected: true, isDiscovering: false, isLocal: true, latencyMs: 4, maxCols: 30
    ) == "elo · 局域网直连 · 4ms")
    check(VoiceDeckTelemetryFormatter.formatHostPill(
        hostName: "elo", hasFullAccess: true, hasHosts: true, isConnected: true, isDiscovering: false, isLocal: true, latencyMs: 4, maxCols: 18
    ) == "elo · 局域网 · 4ms")
    check(VoiceDeckTelemetryFormatter.formatHostPill(
        hostName: "elo", hasFullAccess: true, hasHosts: true, isConnected: true, isDiscovering: false, isLocal: true, latencyMs: 4, maxCols: 12
    ) == "elo · 局域网")
    check(VoiceDeckTelemetryFormatter.formatHostPill(
        hostName: "elo", hasFullAccess: true, hasHosts: true, isConnected: true, isDiscovering: false, isLocal: false, latencyMs: 28, maxCols: 28
    ) == "elo · 在线 · 28ms")
    check(VoiceDeckTelemetryFormatter.formatHostPill(
        hostName: "elo", hasFullAccess: true, hasHosts: true, isConnected: false, isDiscovering: false, isLocal: false, latencyMs: 0, maxCols: 28
    ) == "elo · 离线")
    check(VoiceDeckTelemetryFormatter.formatHostPill(
        hostName: nil, hasFullAccess: false, hasHosts: false, isConnected: false, isDiscovering: false, isLocal: false, latencyMs: 0, maxCols: 28
    ) == "未开启完全访问")
    check(VoiceDeckTelemetryFormatter.formatSTTPill(
        telemetry: fullHUDTelemetry, hasFullAccess: true, hasHosts: true, isConnected: true, maxCols: 32
    ) == "sglang-omni · Qwen3-ASR 1.7B")
    check(VoiceDeckTelemetryFormatter.formatSTTPill(
        telemetry: fullHUDTelemetry, hasFullAccess: true, hasHosts: true, isConnected: true, maxCols: 16
    ) == "Qwen3-ASR 1.7B")

    // 22.5 BackgroundMicGuideSpec first-entry / dismiss / armed / sharedActive visibility logic
    check(BackgroundMicGuideSpec.defaultsKey == "voiceDeckBgMicGuideSeen")
    // First entry with full access & paired hosts, not armed, not shared -> SHOW
    check(BackgroundMicGuideSpec.shouldShow(hasSeenGuide: false, isArmed: false, sharedActive: false, hasFullAccess: true, hasHosts: true))
    // After user dismissed or tapped background mic (hasSeenGuide = true) -> HIDE
    check(!BackgroundMicGuideSpec.shouldShow(hasSeenGuide: true, isArmed: false, sharedActive: false, hasFullAccess: true, hasHosts: true))
    // Once background mic is armed -> AUTO HIDE
    check(!BackgroundMicGuideSpec.shouldShow(hasSeenGuide: false, isArmed: true, sharedActive: false, hasFullAccess: true, hasHosts: true))
    // When shared mic is already online -> AUTO HIDE
    check(!BackgroundMicGuideSpec.shouldShow(hasSeenGuide: false, isArmed: false, sharedActive: true, hasFullAccess: true, hasHosts: true))
    // Missing Full Access or unpaired -> HIDE (setup guide handles those)
    check(!BackgroundMicGuideSpec.shouldShow(hasSeenGuide: false, isArmed: false, sharedActive: false, hasFullAccess: false, hasHosts: true))
    check(!BackgroundMicGuideSpec.shouldShow(hasSeenGuide: false, isArmed: false, sharedActive: false, hasFullAccess: true, hasHosts: false))

    // 22.6 Streaming cadence & PC-synced live-caption stage transitions (.spectrum -> .liveCaption -> .recovery)
    check(VoiceDeckStreamingSpec.sharedMicPreviewInterval >= 0.50 && VoiceDeckStreamingSpec.sharedMicPreviewInterval <= 0.70)
    check(VoiceDeckStreamingSpec.localMicPreviewInterval <= 0.85)
    check(VoiceDeckStreamingSpec.hostMicPreviewInterval <= 0.85)
    check(VoiceDeckStreamingSpec.recordingTickInterval <= 0.25)

    // Standby or pre-speech recording shows full 21-bar .spectrum
    check(VoiceDeckStageSpec.resolveMode(
        isActiveSession: false, liveCaptionText: "", hasPending: false, hasBuffered: false, needsGuide: false, hasIdleFeedback: false
    ) == .spectrum)
    check(VoiceDeckStageSpec.resolveMode(
        isActiveSession: true, liveCaptionText: "   ", hasPending: false, hasBuffered: false, needsGuide: false, hasIdleFeedback: false
    ) == .spectrum)
    // Instant transition to .liveCaption (compact wave ribbon + scrolling subtitle) once text flows in
    check(VoiceDeckStageSpec.resolveMode(
        isActiveSession: true, liveCaptionText: "今天天气不错", hasPending: false, hasBuffered: false, needsGuide: false, hasIdleFeedback: false
    ) == .liveCaption)
    // Pending recovery / setup guide / offline buffer / idle error always take .recovery
    check(VoiceDeckStageSpec.resolveMode(
        isActiveSession: false, liveCaptionText: "今天天气不错", hasPending: true, hasBuffered: false, needsGuide: false, hasIdleFeedback: false
    ) == .recovery)
    check(VoiceDeckStageSpec.resolveMode(
        isActiveSession: true, liveCaptionText: "暂存", hasPending: false, hasBuffered: true, needsGuide: false, hasIdleFeedback: false
    ) == .recovery)
    check(VoiceDeckStageSpec.resolveMode(
        isActiveSession: false, liveCaptionText: "", hasPending: false, hasBuffered: false, needsGuide: true, hasIdleFeedback: false
    ) == .recovery)
    check(VoiceDeckStageSpec.resolveMode(
        isActiveSession: false, liveCaptionText: "", hasPending: false, hasBuffered: false, needsGuide: false, hasIdleFeedback: true
    ) == .recovery)

    // 22.7 Source & wiring sanity checks (VoiceDeckView, 21-bar LiquidSpectrumView, IMECompute.Route)
    let iosRootDir = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let deckSrc = try String(contentsOf: iosRootDir.appendingPathComponent("MypelessKeyboard/VoiceDeckView.swift"), encoding: .utf8)
    let computeSrc = try String(contentsOf: iosRootDir.appendingPathComponent("IMECompute.swift"), encoding: .utf8)
    check(deckSrc.contains("final class LiquidSpectrumView: UIView"))
    check(deckSrc.contains("static let barCount = 21"))
    check(deckSrc.contains("layoutLiveCaptionStage"))
    check(deckSrc.contains("⚡ 后台麦"))
    check(deckSrc.contains("后台麦就绪"))
    check(deckSrc.contains("点右上「后台麦」会拉起主 App 激活后台麦，再点左上角返回即可秒开语音"))
    check(deckSrc.contains("跳过润色"))
    check(deckSrc.contains("重说"))
    check(deckSrc.contains(".disableKeyboardScrollEdgeEffects()"))
    check(!deckSrc.contains("UIPasteControl"))
    let remoteSrc = try String(contentsOf: iosRootDir.appendingPathComponent("RemoteInput.swift"), encoding: .utf8)
    check(remoteSrc.contains("UINotificationFeedbackGenerator()"))
    check(remoteSrc.contains(".notificationOccurred(.success)"))
    check(remoteSrc.contains("↖"))
    check(remoteSrc.contains("后台麦已激活 · 轻点左上角返回原应用，之后 15 分钟内免跳转秒开语音"))
    check(computeSrc.contains("typealias Route = IMEEndpoint"))
    check(computeSrc.contains("aiSessionCachePct"))
    check(computeSrc.contains("sttLabel"))
    check(computeSrc.contains("sharedMicActive"))
}
print("Voice Deck telemetry, 4-tier AI HUD formatting, cachePct -1 vs 0%, PC-synced live caption, and BackgroundMicGuideSpec tests passed")

// MARK: - 23. Pinyin Preedit Syllable Spacing Formatter Tests

do {
    // Full multi-syllable pinyin segmentation
    check(PinyinDecoder.formatPreedit("fansile") == "fan si le")
    check(PinyinDecoder.formatPreedit("jintiantianqizhenhao") == "jin tian tian qi zhen hao")
    check(PinyinDecoder.formatPreedit("nihao") == "ni hao")
    check(PinyinDecoder.formatPreedit("zhongguo") == "zhong guo")
    check(PinyinDecoder.formatPreedit("fansi") == "fan si")
    check(PinyinDecoder.formatPreedit("wanshang") == "wan shang")
    check(PinyinDecoder.formatPreedit("tiananmen") == "tian an men")
    check(PinyinDecoder.formatPreedit("lvyou") == "lv you")

    // Incomplete trailing syllables & zero-flicker mid-typing prefixes
    check(PinyinDecoder.formatPreedit("jint") == "jin t")
    check(PinyinDecoder.formatPreedit("zh") == "zh")
    check(PinyinDecoder.formatPreedit("zhon") == "zhon")
    check(PinyinDecoder.formatPreedit("jintia") == "jin tia")
    check(PinyinDecoder.formatPreedit("beij") == "bei j")
    check(PinyinDecoder.formatPreedit("a") == "a")
    check(PinyinDecoder.formatPreedit("") == "")

    // Explicit apostrophe preservation
    check(PinyinDecoder.formatPreedit("xi'an") == "xi'an")
    check(PinyinDecoder.formatPreedit("xian") == "xian")
    check(PinyinDecoder.formatPreedit("bei'jing") == "bei'jing")
    check(PinyinDecoder.formatPreedit("woquxi'an") == "wo qu xi'an")
    check(PinyinDecoder.formatPreedit("xi'") == "xi'")

    // English words & non-pinyin sequences stay intact
    for word in ["iphone", "github", "gpt", "hello", "android", "chatgpt", "swift", "xcode", "ok", "at", "os", "nh", "bjdx"] {
        check(PinyinDecoder.formatPreedit(word) == word)
    }

    // Session preedit vs rawPreedit (Enter commits raw without inserted spaces)
    var sp = PinyinSession()
    for ch in "fansile" { _ = sp.send(.type(String(ch))) }
    check(sp.raw == "fansile" && sp.preedit == "fan si le" && sp.rawPreedit == "fansile")
    check(sp.send(.enter) == [.insert("fansile")])

    for ch in "github" { _ = sp.send(.type(String(ch))) }
    check(sp.raw == "github" && sp.preedit == "github")
    check(sp.send(.enter) == [.insert("github")])
}
print("Pinyin preedit syllable spacing tests passed")

// MARK: - 24. SyncedClipboardStore, Capsule Formatting & Red-Line Checks

do {
    let clipDir = FileManager.default.temporaryDirectory.appendingPathComponent("synced-clip-\(UUID().uuidString)")
    defer { try? FileManager.default.removeItem(at: clipDir) }

    let store = SyncedClipboardStore(root: clipDir)
    let t0: Int64 = 1_700_000_000_000
    check(store.activeOffer(nowMs: t0) == nil)

    // 24.1 Reject empty / whitespace-only / >64KB text
    check(!store.save(.init(id: "e1", sha256: "s0", text: "", createdAtMs: t0), notify: false))
    check(!store.save(.init(id: "e2", sha256: "s0", text: "   \n\t  ", createdAtMs: t0), notify: false))
    let exact64K = String(repeating: "a", count: SyncedClipboardStore.maxTextBytes)
    let over64K = exact64K + "b"
    check(!store.save(.init(id: "big", sha256: "", text: over64K, createdAtMs: t0), notify: false))
    check(store.activeOffer(nowMs: t0) == nil)

    // Exact 64KB succeeds
    check(store.save(.init(id: "ok64k", sha256: "", text: exact64K, originName: "MacBook Pro", createdAtMs: t0), notify: false))
    let offer64k = store.activeOffer(nowMs: t0 + 1000)
    check(offer64k != nil && offer64k?.text.utf8.count == SyncedClipboardStore.maxTextBytes)
    check(offer64k?.sha256 == SyncedClipboardStore.sha256Hex(of: exact64K))

    // Oversized write must NOT clobber existing valid offer
    check(!store.save(.init(id: "over2", sha256: "", text: over64K, createdAtMs: t0 + 2000), notify: false))
    check(store.activeOffer(nowMs: t0 + 2000)?.id == "ok64k")

    // 24.2 JSON schema round-trip across store instances & multiline/unicode text
    let sampleText = "第一行 \"quote\" \\ path\n第二行 🚀 https://example.com/a?b=1"
    let sampleSha = SyncedClipboardStore.sha256Hex(of: sampleText)
    check(store.save(.init(
        id: "item-1",
        sha256: sampleSha,
        text: sampleText,
        preview: "",
        originName: "Evan's Mac",
        createdAtMs: t0
    ), notify: false))

    let rawJSON = try JSONSerialization.jsonObject(with: Data(contentsOf: store.fileURL)) as! [String: Any]
    for key in ["id", "sha256", "text", "preview", "originName", "createdAtMs", "consumedSha256"] {
        check(rawJSON[key] != nil)
    }
    check(rawJSON["id"] as? String == "item-1")
    check(rawJSON["sha256"] as? String == sampleSha)
    check(rawJSON["text"] as? String == sampleText)
    check(rawJSON["originName"] as? String == "Evan's Mac")

    // Fresh store instance simulates keyboard extension reading host-written file
    let reader = SyncedClipboardStore(root: clipDir)
    let active1 = reader.activeOffer(nowMs: t0 + 299_999)
    check(active1?.id == "item-1" && active1?.text == sampleText && active1?.originName == "Evan's Mac")
    check(active1?.remainingMs(nowMs: t0 + 299_999) == 1)

    // 24.3 5-minute TTL (300_000ms) expiration
    check(reader.activeOffer(nowMs: t0 + 300_000) == nil)
    check(reader.activeOffer(nowMs: t0 + 300_001) == nil)
    check(active1?.isExpired(nowMs: t0 + 299_999) == false)
    check(active1?.isExpired(nowMs: t0 + 300_000) == true)

    // 24.4 markConsumed persists across restarts & deduplicates repeated pushes of same sha256
    reader.markConsumed(sampleSha, notify: false)
    check(reader.activeOffer(nowMs: t0 + 1000) == nil)
    check(SyncedClipboardStore(root: clipDir).activeOffer(nowMs: t0 + 1000) == nil)
    // Re-saving same sha256 (duplicate sync from Mac) remains suppressed!
    check(store.save(.init(
        id: "item-1-dup",
        sha256: sampleSha,
        text: sampleText,
        originName: "Evan's Mac",
        createdAtMs: t0 + 5000
    ), notify: false))
    check(SyncedClipboardStore(root: clipDir).activeOffer(nowMs: t0 + 6000) == nil)

    // New item with different sha256 immediately becomes active
    let secondText = "验证码 839201"
    let secondSha = SyncedClipboardStore.sha256Hex(of: secondText)
    check(store.save(.init(
        id: "item-2",
        sha256: secondSha,
        text: secondText,
        originName: "Mac",
        createdAtMs: t0 + 10_000
    ), notify: false))
    let active2 = SyncedClipboardStore(root: clipDir).activeOffer(nowMs: t0 + 11_000)
    check(active2?.id == "item-2" && active2?.text == secondText)

    // 24.5 UTF-8 safe capping never breaks multibyte scalar
    let cappedCJK = SyncedClipboardStore.capUTF8("你好世界", maxBytes: 7)
    check(cappedCJK == "你好" && cappedCJK.utf8.count == 6)

    // 24.6 Concurrent atomic write stress test
    let group = DispatchGroup()
    let concQueue = DispatchQueue(label: "test.synced.clip.conc", attributes: .concurrent)
    for i in 0..<24 {
        group.enter()
        concQueue.async {
            let s = SyncedClipboardStore(root: clipDir)
            let txt = "concurrent payload #\(i)"
            _ = s.save(.init(id: "c-\(i)", sha256: "", text: txt, originName: "Mac", createdAtMs: t0 + Int64(i * 10)), notify: false)
            _ = s.activeOffer(nowMs: t0 + 5000)
            group.leave()
        }
    }
    group.wait()
    let finalAfterConc = SyncedClipboardStore(root: clipDir).activeOffer(nowMs: t0 + 5000)
    check(finalAfterConc != nil && finalAfterConc!.text.hasPrefix("concurrent payload #"))

    // 24.7 SyncedClipboardCapsuleSpec formatting
    let fmtDefault = SyncedClipboardCapsuleSpec.format(originName: "", preview: "  hello\n\tworld  ")
    check(fmtDefault.preferredTitles.first == "📋 Mac: hello world")
    check(fmtDefault.compactTitles.last == "📋 Mac")
    let fmtLong = SyncedClipboardCapsuleSpec.format(
        originName: "Mac",
        preview: "这是一段非常长非常长来自电脑剪贴板的同步文本预览内容用来测试单行截断效果"
    )
    check(fmtLong.preferredTitles.first?.hasPrefix("📋 Mac: ") == true)
    check(fmtLong.preferredTitles.first?.hasSuffix("…") == true)
    check(fmtLong.compactTitles.first?.hasSuffix("…") == true)

    // 24.8 Red-line & host/keyboard wiring verification
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let remoteSrc = try String(contentsOf: iosRoot.appendingPathComponent("RemoteInput.swift"), encoding: .utf8)
    let storeSrc = try String(contentsOf: iosRoot.appendingPathComponent("SyncedClipboardStore.swift"), encoding: .utf8)
    let topStripSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/TopStripView.swift"), encoding: .utf8)
    let kvcSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"), encoding: .utf8)
    check(remoteSrc.contains("case \"setSyncedClipboard\":"))
    check(remoteSrc.contains("case \"readClipboard\":"))
    check(remoteSrc.contains("case \"writeClipboard\":"))
    check(!remoteSrc.contains("UIPasteControl"))
    check(!remoteSrc.contains("objc_copyClassList"))
    check(!topStripSrc.contains("UIPasteControl"))
    check(!kvcSrc.contains("UIPasteControl"))
    check(!storeSrc.contains("UIPasteControl"))
    check(storeSrc.contains("mypeless.ime.clipboard.updated"))
    check(kvcSrc.contains("SyncedClipboardStore.updatedNotification"))
    check(kvcSrc.contains("pasteSyncedClipboardFromTopStrip"))
    check(kvcSrc.contains("dismissSyncedClipboard"))
    check(kvcSrc.contains("markConsumed"))
}
print("SyncedClipboardStore, capsule formatting, and red-line tests passed")

// MARK: - 25. RemoteInput Silent Volume Control Regression Checks

do {
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let remoteSrc = try String(contentsOf: iosRoot.appendingPathComponent("RemoteInput.swift"), encoding: .utf8)
    check(!remoteSrc.contains("min(max(savedSystemVolume"))
    check(!remoteSrc.contains("x: -2000"))
    check(remoteSrc.contains("volumeBaseline = savedSystemVolume"))
    check(remoteSrc.contains("volumeTouchedByUser"))
    check(remoteSrc.contains("CGRect(x: 0, y: 0, width: 1, height: 1)"))
}
print("RemoteInput silent volume control regression checks passed")

// MARK: - 26. Rapid-Tap Feel Regression Checks (iOS + Android)

do {
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let mobileRoot = iosRoot.deletingLastPathComponent()
    let gridSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardGrid.swift"), encoding: .utf8)
    let popupSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyPopupView.swift"), encoding: .utf8)
    let barSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/CandidateBar.swift"), encoding: .utf8)
    let kvcSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"), encoding: .utf8)
    let embeddedIosSrc = try String(contentsOf: iosRoot.appendingPathComponent("EmbeddedKeyboard.swift"), encoding: .utf8)

    // iOS: press-order rollover snapshot including chorded Shift, touchDown delete, no drift swallow
    check(gridSrc.contains("orderTouches(&rolloverScratch)"))
    check(!KeyStroke.shift.isRolloverEligible)
    check(gridSrc.contains("if track.stroke == .delete {\n                dispatch(track)"))
    check(!gridSrc.contains("Never allow a character touch to slide down onto"))
    check(gridSrc.contains("if elapsed <= KeyboardLayoutSpec.doubleSpaceThreshold"))

    // iOS: instant popup path updates without implicit Core Animation lag
    check(popupSrc.contains("CATransaction.setDisableActions(true)"))

    // iOS: CandidateBar width cache and conditional layoutIfNeeded
    check(barSrc.contains("widthCache"))
    check(barSrc.contains("candidatesChanged("))

    // iOS: background lexicon boost/assoc off @MainActor & cached polish context
    check(kvcSrc.contains("Task.detached(priority: priority)"))
    check(kvcSrc.contains("cachedPolishHasContext"))

    // iOS: EmbeddedKeyboard queues fast space/punct during active decode
    check(embeddedIosSrc.contains("queuedEvents"))

    // Android: press-order rollover snapshot, backspace drag-out cancel, non-char slop, latest-wins worker
    let androidRoot = mobileRoot.appendingPathComponent("android")
    let kbKt = try String(contentsOf: androidRoot.appendingPathComponent("IMEKeyboard.kt"), encoding: .utf8)
    let pinyinInputKt = try String(contentsOf: androidRoot.appendingPathComponent("PinyinInput.kt"), encoding: .utf8)
    let imeKt = try String(contentsOf: androidRoot.appendingPathComponent("MypelessIME.kt"), encoding: .utf8)
    let engineKt = try String(contentsOf: androidRoot.appendingPathComponent("SharedPinyinEngine.kt"), encoding: .utf8)
    let embeddedKt = try String(contentsOf: androidRoot.appendingPathComponent("EmbeddedKeyboardController.kt"), encoding: .utf8)

    check(kbKt.contains("soundExecutor"))
    check(kbKt.contains("held.precedes(track)") && kbKt.contains("rolloverScratch.add(held)"))
    check(kbKt.contains("KeyKind.SHIFT"))
    check(kbKt.contains("if (!inside && deleting && pid == deletePointerId)"))
    check(!kbKt.contains("Never retarget a character press onto a bottom-row switch key."))
    check(pinyinInputKt.contains("drainDecodeLoop"))
    check(pinyinInputKt.contains("acceptPrepared"))
    check(imeKt.contains("input.activeSpan == preedit"))
    check(imeKt.contains("cachedPolishHasContext"))
    check(engineKt.contains("STAMP_TTL_MS"))
    check(embeddedKt.contains("drainDecodeLoop"))
    check(embeddedKt.contains("acceptPrepared"))
}
print("Rapid-tap feel regression checks (iOS + Android) passed")

// MARK: - 27. IME Persistent Connection & Keep-Alive Regression Checks (iOS + Android)

do {
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let mobileRoot = iosRoot.deletingLastPathComponent()
    let androidRoot = mobileRoot.appendingPathComponent("android")

    // iOS IMECompute: single shared URLSession with Keep-Alive, zero per-request session creation/invalidation
    let computeSrc = try String(contentsOf: iosRoot.appendingPathComponent("IMECompute.swift"), encoding: .utf8)
    check(computeSrc.contains("private static let sharedSession: URLSession"))
    check(computeSrc.contains("private static let sessionDelegate = IMESharedSessionDelegate()"))
    check(!computeSrc.contains("finishTasksAndInvalidate()"))
    check(computeSrc.contains("config.urlCache = nil"))
    check(computeSrc.contains("config.httpCookieStorage = nil"))
    check(computeSrc.contains("config.urlCredentialStorage = nil"))
    check(computeSrc.contains("config.httpMaximumConnectionsPerHost = 6"))
    check(computeSrc.contains("streams.removeValue(forKey: taskIdentifier)"))
    check(computeSrc.contains("registerStream(receiver, for: task.taskIdentifier)"))
    // Count URLSession(configuration: occurrences — must be exactly 1 (the shared singleton)
    let sessionCtorCount = computeSrc.components(separatedBy: "URLSession(configuration:").count - 1
    check(sessionCtorCount == 1)
    check(computeSrc.contains("buffer.removeAll(keepingCapacity: false)"))

    // iOS KeyboardViewController: preserve processing on disappear (privacy stop for listening/opening) + zero-reprobe
    let kvcSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"), encoding: .utf8)
    check(kvcSrc.contains("let preserveProcessing = phase == .processing && hasFullAccess && !secure"))
    check(kvcSrc.contains("closeCapture(cancelHostSession: false)"))
    check(kvcSrc.contains("closeCapture(cancelHostSession: true)"))
    check(kvcSrc.contains("persistActiveProcessingTaskIfNeeded()"))
    check(kvcSrc.contains("resumePreservedProcessingIfNeeded()"))
    check(kvcSrc.contains("restorePersistedProcessingTaskIfNeeded()"))
    check(kvcSrc.contains("clearMarkedTextBeforeDisappear()"))
    check(kvcSrc.contains("private static let routeFreshnessWindowSeconds: TimeInterval = 30.0"))
    check(kvcSrc.contains("func isRouteCacheFresh(revision: Int) -> Bool"))
    check(kvcSrc.contains("private static var warmRouteCache: WarmRouteCache?"))
    check(kvcSrc.contains("loadedRevision != self.lastVerifiedConfigRevision"))
    check(kvcSrc.contains("try? IMEStore.save(nil, account: HostVoiceBridgeSpec.proxyStateAccount)"))
    check(kvcSrc.contains("if initialPage == .hosts {"))
    check(kvcSrc.contains("if next == .hosts {"))

    // Android IMECompute: HTTP Keep-Alive (skip disconnect on normal completion, still disconnect on error/cancel)
    let imeComputeKt = try String(contentsOf: androidRoot.appendingPathComponent("IMECompute.kt"), encoding: .utf8)
    let keepAliveFlags = imeComputeKt.components(separatedBy: "var keepAlive = false").count - 1
    check(keepAliveFlags == 4) // verify, predictIMECandidate, requestJson, requestStream
    check(imeComputeKt.contains("if (!keepAlive) {"))
    check(imeComputeKt.contains("if (!keepAlive || cancelHandle?.cancelled == true) {"))
    check(imeComputeKt.contains("probe.inputStream?.close()"))

    // Android MypelessIME: skip redundant LAN discover() when HostComputeBridge.isProxyReady() and revision unchanged
    let imeKt = try String(contentsOf: androidRoot.appendingPathComponent("MypelessIME.kt"), encoding: .utf8)
    check(imeKt.contains("private fun shouldSkipDiscoverOnStart(): Boolean"))
    check(imeKt.contains("private fun effectiveConfigRevision(snap: IMEConfigSnapshot?): Int"))
    check(imeKt.contains("if (prevChoice != choice || !shouldSkipDiscoverOnStart()) {"))
    check(imeKt.contains("val dropped = lastProxyReady && !nextProxyReady"))
    check(imeKt.contains("if (dropped) {"))
    check(imeKt.contains("if (subPage == DrawerSubPage.HOSTS) {"))
    check(imeKt.contains("if (drawerSubPage == DrawerSubPage.HOSTS) {"))
}
print("IME persistent connection & Keep-Alive regression checks (iOS + Android) passed")

// MARK: - Section: Team-scoped Bundle ID Identity & Keychain/Notification Isolation
do {
    let officialStable = "com.ybbapp.mypeless.remote"
    let officialBeta = "com.ybbapp.mypeless.remote.beta"
    let teamStable = "com.ybbapp.mypeless.abc123def4.remote"
    let teamBeta = "com.ybbapp.mypeless.abc123def4.remote.beta"

    // Host base stripping across all extension suffixes
    for (raw, want) in [
        (officialStable, officialStable),
        (officialStable + ".keyboard", officialStable),
        (officialStable + ".liveactivity", officialStable),
        (officialStable + ".watchkitapp", officialStable),
        (teamStable, teamStable),
        (teamStable + ".keyboard", teamStable),
        (teamStable + ".liveactivity", teamStable),
        (teamStable + ".watchkitapp", teamStable),
        (teamBeta, teamBeta),
        (teamBeta + ".keyboard", teamBeta),
        (teamBeta + ".liveactivity", teamBeta),
        (teamBeta + ".watchkitapp", teamBeta),
    ] {
        check(MypelessBundleIdentity.hostBaseID(from: raw) == want)
    }

    // Beta detection strictly checks trailing .beta on host base ID
    check(!MypelessBundleIdentity.isBeta(bundleIdentifier: officialStable))
    check(!MypelessBundleIdentity.isBeta(bundleIdentifier: officialStable + ".keyboard"))
    check(MypelessBundleIdentity.isBeta(bundleIdentifier: officialBeta))
    check(MypelessBundleIdentity.isBeta(bundleIdentifier: officialBeta + ".keyboard"))
    check(!MypelessBundleIdentity.isBeta(bundleIdentifier: teamStable))
    check(MypelessBundleIdentity.isBeta(bundleIdentifier: teamBeta))
    check(MypelessBundleIdentity.isBeta(bundleIdentifier: teamBeta + ".liveactivity"))
    check(!MypelessBundleIdentity.isBeta(bundleIdentifier: "com.beta.example.remote"))

    // Legacy official Keychain & notification names remain 100% unchanged
    check(MypelessBundleIdentity.sharedKeychainService(bundleIdentifier: officialStable) == "com.ybbapp.mypeless.ime.config")
    check(MypelessBundleIdentity.sharedKeychainService(bundleIdentifier: officialStable + ".keyboard") == "com.ybbapp.mypeless.ime.config")
    check(MypelessBundleIdentity.sharedKeychainService(bundleIdentifier: officialBeta) == "com.ybbapp.mypeless.ime.config.beta")
    check(MypelessBundleIdentity.sharedKeychainService(bundleIdentifier: officialBeta + ".keyboard") == "com.ybbapp.mypeless.ime.config.beta")
    check(MypelessBundleIdentity.notificationSuffix(bundleIdentifier: officialStable) == "")
    check(MypelessBundleIdentity.notificationSuffix(bundleIdentifier: officialBeta) == ".beta")
    check(HostVoiceBridgeSpec.stateNotification(bundleID: officialStable) == "mypeless.ime.voice.state")
    check(HostVoiceBridgeSpec.stateNotification(bundleID: officialBeta + ".keyboard") == "mypeless.ime.voice.state.beta")

    // Team-scoped builds share Keychain & Darwin notifications between host and all extensions,
    // while staying isolated from official and from other teams.
    check(MypelessBundleIdentity.sharedKeychainService(bundleIdentifier: teamStable) == teamStable + ".ime.config")
    check(MypelessBundleIdentity.sharedKeychainService(bundleIdentifier: teamStable + ".keyboard") == teamStable + ".ime.config")
    check(MypelessBundleIdentity.sharedKeychainService(bundleIdentifier: teamStable + ".liveactivity") == teamStable + ".ime.config")
    check(MypelessBundleIdentity.sharedKeychainService(bundleIdentifier: teamBeta + ".keyboard") == teamBeta + ".ime.config")
    check(MypelessBundleIdentity.watchSyncService(bundleIdentifier: teamStable) == teamStable + ".watch.sync")
    check(MypelessBundleIdentity.watchSyncService(bundleIdentifier: teamStable + ".watchkitapp") == teamStable + ".watch.sync")
    check(MypelessBundleIdentity.keyboardBundleID(bundleIdentifier: teamStable) == teamStable + ".keyboard")
    check(MypelessBundleIdentity.keyboardBundleID(bundleIdentifier: teamStable + ".keyboard") == teamStable + ".keyboard")
    check(HostVoiceBridgeSpec.pingNotification(bundleID: teamStable) == "mypeless.ime.voice.ping." + teamStable)
    check(HostVoiceBridgeSpec.pingNotification(bundleID: teamStable + ".keyboard") == "mypeless.ime.voice.ping." + teamStable)
    check(HostVoiceBridgeSpec.proxyRequestNotification(bundleID: teamBeta + ".keyboard") == "mypeless.ime.proxy.request." + teamBeta)
    check(HostVoiceBridgeSpec.proxyResponseNotification(bundleID: teamBeta) == "mypeless.ime.proxy.response." + teamBeta)
    check(HostVoiceBridgeSpec.proxyStateUpdatedNotification(bundleID: teamBeta) == "mypeless.ime.proxy.state.updated." + teamBeta)
    check(HostVoiceBridgeSpec.skipPolishNotification(bundleID: teamStable + ".keyboard") == "mypeless.ime.voice.skipPolish." + teamStable)
    check(ReturnAppRegistry.resolve(bundleID: teamStable) == nil)
    check(ReturnAppRegistry.resolve(bundleID: teamBeta) == nil)
}
print("Team-scoped Bundle ID identity & isolation checks passed")

// MARK: - 33. MPYFile mmap, Lock-Free Concurrent Reads & Boundary Checks

do {
    let mmapDir = FileManager.default.temporaryDirectory.appendingPathComponent("mypeless-mmap-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: mmapDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: mmapDir) }

    let sampleRows: [Row] = [
        ("北京", "beijing", "bj", 90000),
        ("大学", "daxue", "dx", 85000),
        ("向量数据库", "xiangliangshujuku", "xlsjk", 70000),
        ("人工智能", "rengongzhineng", "rgzn", 95000),
        ("键盘", "jianpan", "jp", 60000),
    ]
    let packData = pack(sampleRows, personal: false)
    let packURL = mmapDir.appendingPathComponent("base-mmap.pack")
    try packData.write(to: packURL)

    let mapped = try MPYFile(url: packURL, personal: false, bundled: true)
    check(mapped.isMemoryMapped)
    check(mapped.words == sampleRows.count)
    check(mapped.readings == sampleRows.count)
    check(mapped.byteSize == packData.count)

    // Out-of-bounds boundaries throw MPYError.invalid
    check((try? mapped.word(-1)) == nil)
    check((try? mapped.word(mapped.words)) == nil)
    check((try? mapped.key(-1, false)) == nil)
    check((try? mapped.key(mapped.readings, true)) == nil)
    check((try? mapped.indexed(-1, false)) == nil)
    check((try? mapped.indexed(mapped.readings, true)) == nil)

    // Full-validated mmap file also works and verifies SHA-256
    let fullMapped = try MPYFile(url: packURL, personal: false, bundled: false)
    check(fullMapped.isMemoryMapped)
    check(fullMapped.sha == mapped.sha)

    // Lock-free concurrent reads across multiple threads must produce identical results
    let errorLock = NSLock()
    var failed = false
    DispatchQueue.concurrentPerform(iterations: 64) { iter in
        let id = iter % mapped.words
        do {
            let w = try mapped.word(id)
            let kFull = try mapped.key(id, false)
            let kShort = try mapped.key(id, true)
            let owner = try mapped.wordID(id)
            if w.text.isEmpty || kFull.isEmpty || kShort.isEmpty || owner < 0 || owner >= mapped.words {
                errorLock.lock(); failed = true; errorLock.unlock()
            }
            let dec = PinyinDecoder(base: mapped, personal: nil)
            let cands = try dec.decode("xiangliangshujuku", previous: "", generation: iter)
            if cands.first?.text != "向量数据库" {
                errorLock.lock(); failed = true; errorLock.unlock()
            }
        } catch {
            errorLock.lock(); failed = true; errorLock.unlock()
        }
    }
    check(!failed)

    // Truncated / bad-magic files fail cleanly
    let badURL = mmapDir.appendingPathComponent("bad.pack")
    try Data("NOPE".utf8).write(to: badURL)
    check((try? MPYFile(url: badURL, personal: false, bundled: true)) == nil)
    var corrupted = packData
    corrupted[corrupted.count - 1] ^= 0xFF
    let corruptURL = mmapDir.appendingPathComponent("corrupt.pack")
    try corrupted.write(to: corruptURL)
    check((try? MPYFile(url: corruptURL, personal: false, bundled: false)) == nil)
}
print("MPYFile mmap, lock-free concurrency & boundary tests passed")

// MARK: - 34. UserLexiconStore COW Snapshot, Debounced Flush, Short/Prefix Recall & Capacity

do {
    check(UserLexiconStore.maxWords == 10_000)
    check(UserLexiconStore.maxBigrams == 20_000)
    check(UserLexiconStore.deriveShort(from: "xiangliangshujuku") == "xlsjk")
    check(UserLexiconStore.deriveShort(from: "xiang'liang'shu'ju'ku") == "xlsjk")
    check(UserLexiconStore.deriveShort(from: "rengongzhineng") == "rgzn")
    check(UserLexiconStore.deriveShort(from: "beijingdaxue") == "bjdx")

    let cowDir = FileManager.default.temporaryDirectory.appendingPathComponent("mypeless-cow-\(UUID().uuidString)")
    defer { try? FileManager.default.removeItem(at: cowDir) }
    let learningFile = cowDir.appendingPathComponent("learning.json")

    let store = UserLexiconStore(root: cowDir)
    store.recordCommit(text: "向量数据库", pinyin: "xiangliangshujuku", prevContext: "部署", secure: false)
    store.recordCommit(text: "向量数据库", pinyin: "xiangliangshujuku", prevContext: "部署", secure: false)

    // Immediate in-memory COW visibility before debounced disk flush completes
    check(store.learnedWords(forPinyin: "xiangliangshujuku", limit: 4) == ["向量数据库"])
    check(store.learnedWords(forPinyin: "xlsjk", limit: 4) == ["向量数据库"])
    check(store.learnedWords(forPinyin: "xiangliang", limit: 4) == ["向量数据库"])
    check(store.learnedMatches(forPinyin: "xiangliangshujuku", limit: 4).first == .init(text: "向量数据库", kind: .exact))
    check(store.learnedMatches(forPinyin: "xlsjk", limit: 4).first == .init(text: "向量数据库", kind: .short))
    check(store.learnedMatches(forPinyin: "xiangliang", limit: 4).first == .init(text: "向量数据库", kind: .prefix))
    check(store.associations(after: "今天部署", limit: 4) == ["向量数据库"])

    // Debounced write must not have synchronously blocked/written the file yet
    check(!FileManager.default.fileExists(atPath: learningFile.path))

    // Picking via short or prefix must NOT clobber full learned pinyin
    store.recordCommit(text: "向量数据库", pinyin: "xlsjk", prevContext: nil, secure: false)
    store.recordCommit(text: "向量数据库", pinyin: "xiangliang", prevContext: nil, secure: false)
    check(store.learnedWords(forPinyin: "xiangliangshujuku", limit: 4) == ["向量数据库"])

    // Prefix recall surfaces completion WITHOUT hijacking #1 from exact dictionary word
    let exactBase = [PinyinCandidate(text: "向量", consumed: 10, last: "向量", generation: 1)]
    let prefixMerged = UserLexiconBridge.apply(store: store, raw: "xiangliang", candidates: exactBase, generation: 1)
    check(prefixMerged.first?.text == "向量")
    check(prefixMerged.contains { $0.text == "向量数据库" && $0.consumed == 10 })

    // Short recall surfaces "向量数据库" as #1 on raw fallback
    let shortFallback = [PinyinCandidate(text: "xlsjk", consumed: 5, last: "", generation: 2)]
    let shortMerged = UserLexiconBridge.apply(store: store, raw: "xlsjk", candidates: shortFallback, generation: 2)
    check(shortMerged.first?.text == "向量数据库" && shortMerged.first?.consumed == 5)

    // Explicit flush() persists everything immediately for restart
    store.flush()
    check(FileManager.default.fileExists(atPath: learningFile.path))
    let reloaded = UserLexiconStore(root: cowDir)
    check(reloaded.learnedWords(forPinyin: "xiangliangshujuku", limit: 4) == ["向量数据库"])
    check(reloaded.learnedWords(forPinyin: "xlsjk", limit: 4) == ["向量数据库"])
    check(reloaded.learnedWords(forPinyin: "xiangliang", limit: 4) == ["向量数据库"])
    check(reloaded.associations(after: "部署", limit: 4) == ["向量数据库"])

    // Concurrent readers + writers never deadlock or corrupt state
    let group = DispatchGroup()
    let bgQueue = DispatchQueue(label: "mypeless.cow.test", attributes: .concurrent)
    for i in 0..<8 {
        group.enter()
        bgQueue.async {
            for j in 0..<40 {
                if i % 2 == 0 {
                    store.recordCommit(text: "词条\(i)\(j)", pinyin: "citiao", prevContext: "测试", secure: false)
                } else {
                    _ = store.learnedWords(forPinyin: "xiangliang", limit: 6)
                    _ = store.learnedWords(forPinyin: "xlsjk", limit: 6)
                    _ = store.associations(after: "测试", limit: 6)
                    _ = store.boostCandidates(pinyin: "xiangliangshujuku", base: [("向量数据库", 100)])
                }
            }
            group.leave()
        }
    }
    check(group.wait(timeout: .now() + 5) == .success)
    store.flush()
}
print("UserLexiconStore COW snapshot, debounce flush & short/prefix recall tests passed")

// MARK: - 35. Rapid Typing / Rollover Session Ordering Without Blocking

do {
    var session = PinyinSession()
    for ch in "nihao" { _ = session.send(.type(String(ch))) }
    check(session.composing && session.raw == "nihao")
    // Space with no fresh candidates commits raw preedit cleanly without dropping keys
    let spaceActions = session.send(.space)
    check(spaceActions == [.insert("nihao")])
    check(!session.composing && session.raw.isEmpty)
    // Immediate next word starts cleanly with zero dropped letters
    for ch in "shijie" { _ = session.send(.type(String(ch))) }
    check(session.composing && session.raw == "shijie")

    // Source regression checks for UIKit keyboard feel & anti-stall invariants
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let gridSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardGrid.swift"), encoding: .utf8)
    let popupSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyPopupView.swift"), encoding: .utf8)
    let kvcSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"), encoding: .utf8)
    let embSrc = try String(contentsOf: iosRoot.appendingPathComponent("EmbeddedKeyboard.swift"), encoding: .utf8)

    // 4-slot popup pool + enter/dwell/fade animations + rollover soft fade
    check(popupSrc.contains("static let poolSize = 4"))
    check(popupSrc.contains("enterDuration: TimeInterval = 0.045"))
    check(popupSrc.contains("dwellDuration: TimeInterval = 0.045"))
    check(popupSrc.contains("fadeOutDuration: TimeInterval = 0.065"))
    check(gridSrc.contains("popupOverlay?.dismiss(for: other.id, dwell: false, rollover: other.stroke.showsPopup)"))

    // Keycap pressed palette, micro-scale, 80ms release easeOut, single-key update, 90ms guard, tiered haptics
    check(gridSrc.contains("0xbcc7d8"))
    check(gridSrc.contains("0xd5dfec"))
    check(gridSrc.contains("withAlphaComponent(0.42)"))
    check(gridSrc.contains("withAlphaComponent(0.28)"))
    check(gridSrc.contains("withDuration: 0.080"))
    check(gridSrc.contains("TypingMistouchSpec.shouldRedirectFastBottomSwitchToUpperRow"))
    check(gridSrc.contains("TypingMistouchSpec.shouldRetargetCharacterKey"))
    check(gridSrc.contains("PinyinHitBiasSpec.continuationMask"))
    check(gridSrc.contains("edgeSnapHitTest"))
    check(!gridSrc.contains("shouldSuppressFastBottomSwitch"))
    check(gridSrc.contains("UIImpactFeedbackGenerator(style: .rigid)"))
    check(gridSrc.contains("intensity: 0.65"))
    check(gridSrc.contains("intensity: 0.78"))
    check(gridSrc.contains("intensity: 0.48"))
    check(!gridSrc.contains("var wait = !queued.isEmpty"))

    // Head-of-line elimination (60ms watchdog), assoc merge, flush & EmbeddedKeyboard parity
    check(kvcSrc.contains("deadline: .now() + 0.06"))
    check(kvcSrc.contains("flushUserLexiconAsync()"))
    check(kvcSrc.contains("seenAssoc.insert(word).inserted"))
    check(embSrc.contains("deadline: .now() + 0.06"))
    check(embSrc.contains("keyboardGrid.prepareHaptics()"))
    check(embSrc.contains("englishSuggestions.lexiconLookup"))
    check(embSrc.contains("flushUserLexiconAsync()"))
    check(!embSrc.contains("var wait = !queuedEvents.isEmpty"))
}
print("Rapid typing rollover & non-blocking commit ordering tests passed")

// MARK: - 36. Keyboard Gap Precision, Zero Silent Drop, Hysteresis, Edge Snap & Pinyin Continuation Bias

do {
    // 36.1 Zero silent drop on bottom-row switch keys (123 / 中/英)
    // Key height 60pt, dy ~ 5.08pt -> face.frame = [2.8..46.3, 5.08..54.92]
    let switchFace = CGRect(x: 2.8, y: 5.08, width: 43.5, height: 49.84)
    // Tap inside face.frame 10ms after letter tap MUST respond (never redirect or drop)
    check(!TypingMistouchSpec.shouldRedirectFastBottomSwitchToUpperRow(
        pointInKey: CGPoint(x: 24, y: 5.08), faceFrame: switchFace, elapsedSinceLastLetter: 0.010, composing: true
    ))
    check(!TypingMistouchSpec.shouldRedirectFastBottomSwitchToUpperRow(
        pointInKey: CGPoint(x: 24, y: 12.0), faceFrame: switchFace, elapsedSinceLastLetter: 0.010, composing: true
    ))
    check(!TypingMistouchSpec.shouldRedirectFastBottomSwitchToUpperRow(
        pointInKey: CGPoint(x: 4.0, y: 7.0), faceFrame: switchFace, elapsedSinceLastLetter: 0.010, composing: true
    ))
    check(!TypingMistouchSpec.shouldRedirectFastBottomSwitchToUpperRow(
        pointInKey: CGPoint(x: 24, y: 30), faceFrame: switchFace, elapsedSinceLastLetter: 0.010, composing: false
    ))
    // Tap strictly in the top visual gap (< faceFrame.minY) while composing within 70ms -> redirect upward
    check(TypingMistouchSpec.shouldRedirectFastBottomSwitchToUpperRow(
        pointInKey: CGPoint(x: 24, y: 3.0), faceFrame: switchFace, elapsedSinceLastLetter: 0.040, composing: true
    ))
    check(TypingMistouchSpec.shouldRedirectFastBottomSwitchToUpperRow(
        pointInKey: CGPoint(x: 24, y: 0.0), faceFrame: switchFace, elapsedSinceLastLetter: 0.069, composing: true
    ))
    // Outside 70ms window or not composing -> NEVER redirect
    check(!TypingMistouchSpec.shouldRedirectFastBottomSwitchToUpperRow(
        pointInKey: CGPoint(x: 24, y: 3.0), faceFrame: switchFace, elapsedSinceLastLetter: 0.070, composing: true
    ))
    check(!TypingMistouchSpec.shouldRedirectFastBottomSwitchToUpperRow(
        pointInKey: CGPoint(x: 24, y: 3.0), faceFrame: switchFace, elapsedSinceLastLetter: 0.040, composing: false
    ))

    // 36.2 Character-key drag hysteresis (deadband + 3.0pt center advantage)
    let keyW: CGFloat = 39.3
    let deadband = TypingMistouchSpec.retargetDeadband(keyWidth: keyW)
    check(abs(deadband - keyW * 0.24) < 0.01 && deadband > 8.0)
    // Minimum deadband floor is 8.0pt on very narrow one-handed keys
    check(TypingMistouchSpec.retargetDeadband(keyWidth: 28.0) == 8.0)

    let curCenter = CGPoint(x: 100, y: 90)
    let nextCenter = CGPoint(x: 139.3, y: 90)
    let startSeam = CGPoint(x: 118, y: 90)
    // Micro-roll 4pt onto neighbor side -> MUST stay locked on initial key
    check(!TypingMistouchSpec.shouldRetargetCharacterKey(
        startPoint: startSeam,
        currentPoint: CGPoint(x: 122, y: 90),
        currentKeyCenter: curCenter,
        candidateKeyCenter: nextCenter,
        keyWidth: keyW,
        isOnInitialKey: true
    ))
    // Moved 10pt (> deadband 9.43pt) but center advantage < 3.0pt (distCur=20, distNext=19.3) -> blocked
    check(!TypingMistouchSpec.shouldRetargetCharacterKey(
        startPoint: CGPoint(x: 110, y: 90),
        currentPoint: CGPoint(x: 120, y: 90),
        currentKeyCenter: curCenter,
        candidateKeyCenter: nextCenter,
        keyWidth: keyW,
        isOnInitialKey: true
    ))
    // Moved 12pt (> deadband 9.43pt) AND center advantage > 3.0pt (distCur=22, distNext=17.3) -> switches!
    check(TypingMistouchSpec.shouldRetargetCharacterKey(
        startPoint: CGPoint(x: 110, y: 90),
        currentPoint: CGPoint(x: 122, y: 90),
        currentKeyCenter: curCenter,
        candidateKeyCenter: nextCenter,
        keyWidth: keyW,
        isOnInitialKey: true
    ))
    // Already left initial key: small boundary jitter (advantage 2.0pt) does NOT oscillate back
    check(!TypingMistouchSpec.shouldRetargetCharacterKey(
        startPoint: startSeam,
        currentPoint: CGPoint(x: 120.65, y: 90),
        currentKeyCenter: curCenter,
        candidateKeyCenter: nextCenter,
        keyWidth: keyW,
        isOnInitialKey: false
    ))
    // Already left initial key: clear 4.7pt advantage switches smoothly without deadband
    check(TypingMistouchSpec.shouldRetargetCharacterKey(
        startPoint: startSeam,
        currentPoint: CGPoint(x: 122, y: 90),
        currentKeyCenter: curCenter,
        candidateKeyCenter: nextCenter,
        keyWidth: keyW,
        isOnInitialKey: false
    ))

    // 36.3 24pt side drag-out cancel margin
    let gb = CGRect(x: 0, y: 0, width: 393, height: 240)
    check(!TypingMistouchSpec.shouldCancelCharacterByDragOut(
        startPoint: CGPoint(x: 10, y: 90), currentPoint: CGPoint(x: -18, y: 90), keyWidth: 39, gridBounds: gb
    ))
    check(!TypingMistouchSpec.shouldCancelCharacterByDragOut(
        startPoint: CGPoint(x: 383, y: 90), currentPoint: CGPoint(x: 411, y: 90), keyWidth: 39, gridBounds: gb
    ))
    check(!TypingMistouchSpec.shouldCancelCharacterByDragOut(
        startPoint: CGPoint(x: 0, y: 90), currentPoint: CGPoint(x: -22, y: 90), keyWidth: 39, gridBounds: gb
    ))
    check(TypingMistouchSpec.shouldCancelCharacterByDragOut(
        startPoint: CGPoint(x: 0, y: 90), currentPoint: CGPoint(x: -25, y: 90), keyWidth: 39, gridBounds: gb
    ))
    check(TypingMistouchSpec.shouldCancelCharacterByDragOut(
        startPoint: CGPoint(x: 393, y: 90), currentPoint: CGPoint(x: 418, y: 90), keyWidth: 39, gridBounds: gb
    ))

    // 36.4 Outer-edge snapping (zero dead zone, preserves Home Indicator lower 22pt+)
    check(KeyboardEdgeSnapSpec.shouldSnapToGrid(pointInGrid: CGPoint(x: 100, y: -5), gridBounds: gb, allowTop: true))
    check(!KeyboardEdgeSnapSpec.shouldSnapToGrid(pointInGrid: CGPoint(x: 100, y: -5), gridBounds: gb, allowTop: false))
    check(!KeyboardEdgeSnapSpec.shouldSnapToGrid(pointInGrid: CGPoint(x: 100, y: -7), gridBounds: gb, allowTop: true))
    check(KeyboardEdgeSnapSpec.shouldSnapToGrid(pointInGrid: CGPoint(x: 100, y: 252), gridBounds: gb))
    check(!KeyboardEdgeSnapSpec.shouldSnapToGrid(pointInGrid: CGPoint(x: 100, y: 253), gridBounds: gb))
    check(KeyboardEdgeSnapSpec.shouldSnapToGrid(pointInGrid: CGPoint(x: -6, y: 120), gridBounds: gb, snapLeft: true, snapRight: false))
    check(!KeyboardEdgeSnapSpec.shouldSnapToGrid(pointInGrid: CGPoint(x: -6, y: 120), gridBounds: gb, snapLeft: false, snapRight: true))
    check(KeyboardEdgeSnapSpec.shouldSnapToGrid(pointInGrid: CGPoint(x: 399, y: 120), gridBounds: gb, snapLeft: false, snapRight: true))
    check(!KeyboardEdgeSnapSpec.shouldSnapToGrid(pointInGrid: CGPoint(x: 399, y: 120), gridBounds: gb, snapLeft: true, snapRight: false))
    let clampedBottom = KeyboardEdgeSnapSpec.clampedPoint(in: gb, point: CGPoint(x: 200, y: 250))
    check(clampedBottom.x == 200 && clampedBottom.y == 239.5)

    // 36.5 Pinyin legal continuation table & gap-only bias (-4.5pt bonus, -2.0pt thumb Y offset)
    check(PinyinHitBiasSpec.thumbYOffset == -2.0)
    check(PinyinHitBiasSpec.continuationBonus == 4.5)

    // Empty / new syllable start never begins with i, u, v
    check(!PinyinHitBiasSpec.canContinue(composingInput: "", with: "i"))
    check(!PinyinHitBiasSpec.canContinue(composingInput: "", with: "u"))
    check(!PinyinHitBiasSpec.canContinue(composingInput: "", with: "v"))
    check(PinyinHitBiasSpec.canContinue(composingInput: "", with: "y"))
    check(PinyinHitBiasSpec.canContinue(composingInput: "", with: "a"))

    // Incomplete initials/prefixes
    check(PinyinHitBiasSpec.canContinue(composingInput: "zh", with: "a"))
    check(!PinyinHitBiasSpec.canContinue(composingInput: "zh", with: "s"))
    check(PinyinHitBiasSpec.canContinue(composingInput: "sh", with: "e"))
    check(!PinyinHitBiasSpec.canContinue(composingInput: "sh", with: "d"))
    check(PinyinHitBiasSpec.canContinue(composingInput: "sh", with: "i"))
    check(!PinyinHitBiasSpec.canContinue(composingInput: "sh", with: "k"))
    check(PinyinHitBiasSpec.canContinue(composingInput: "n", with: "i"))
    check(!PinyinHitBiasSpec.canContinue(composingInput: "n", with: "j"))
    check(PinyinHitBiasSpec.canContinue(composingInput: "beij", with: "i"))
    check(!PinyinHitBiasSpec.canContinue(composingInput: "beij", with: "o"))

    // Complete syllable "xi": can extend (xiu/xiong/xia/xie/xin) OR start new syllable (not i/u/v)
    check(PinyinHitBiasSpec.canContinue(composingInput: "xi", with: "u")) // xiu
    check(!PinyinHitBiasSpec.canContinue(composingInput: "xi", with: "i")) // neither xii nor new syllable i
    check(PinyinHitBiasSpec.canContinue(composingInput: "xi", with: "s")) // new syllable s...
    check(PinyinHitBiasSpec.canContinue(composingInput: "xi", with: "a")) // xia & new syllable a...

    // Apostrophe resets active segment
    check(PinyinHitBiasSpec.canContinue(composingInput: "ni'h", with: "a"))
    check(!PinyinHitBiasSpec.canContinue(composingInput: "ni'h", with: "s"))
    check(!PinyinHitBiasSpec.canContinue(composingInput: "ni'", with: "u"))
    check(PinyinHitBiasSpec.canContinue(composingInput: "ni'", with: "y"))

    // Invalid/unknown pinyin returns mask 0 (neutral geometric fallback)
    check(PinyinHitBiasSpec.continuationMask(for: "zzzz") == 0)

    // Gap-score tests on realistic 393pt keycaps (dx = 2.8pt -> 5.6pt gap)
    let leftFace = CGRect(x: 2.8, y: 65.08, width: 33.7, height: 49.84)
    let rightFace = CGRect(x: 42.1, y: 65.08, width: 33.7, height: 49.84)
    let gapMid = CGPoint(x: 39.3, y: 90.0)
    // "zh" + gap between a/s (even 1.2pt closer to s) -> a wins!
    let zhMask = PinyinHitBiasSpec.continuationMask(for: "zh")
    let gapCloserRight = CGPoint(x: 40.5, y: 90.0)
    let scoreA = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: gapCloserRight, toFaceFrame: leftFace, keyText: "a", continuationMask: zhMask, applyPinyinBias: true)
    let scoreS = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: gapCloserRight, toFaceFrame: rightFace, keyText: "s", continuationMask: zhMask, applyPinyinBias: true)
    check(scoreA < scoreS)

    // "sh" + gap between e/d -> e wins!
    let shMask = PinyinHitBiasSpec.continuationMask(for: "sh")
    let scoreE = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: gapMid, toFaceFrame: leftFace, keyText: "e", continuationMask: shMask, applyPinyinBias: true)
    let scoreD = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: gapMid, toFaceFrame: rightFace, keyText: "d", continuationMask: shMask, applyPinyinBias: true)
    check(scoreE < scoreD)

    // "n" + gap between i/j -> i wins!
    let nMask = PinyinHitBiasSpec.continuationMask(for: "n")
    let scoreNi = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: gapMid, toFaceFrame: leftFace, keyText: "i", continuationMask: nMask, applyPinyinBias: true)
    let scoreNj = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: gapMid, toFaceFrame: rightFace, keyText: "j", continuationMask: nMask, applyPinyinBias: true)
    check(scoreNi < scoreNj)

    // Empty "" + gap between u/y -> y wins!
    let emptyMask = PinyinHitBiasSpec.continuationMask(for: "")
    let scoreU = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: gapMid, toFaceFrame: leftFace, keyText: "u", continuationMask: emptyMask, applyPinyinBias: true)
    let scoreY = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: gapMid, toFaceFrame: rightFace, keyText: "y", continuationMask: emptyMask, applyPinyinBias: true)
    check(scoreY < scoreU)

    // Both legal ("xi" + gap between a/s) -> falls back to pure geometric nearest distance!
    let xiMask = PinyinHitBiasSpec.continuationMask(for: "xi")
    let scoreXiA = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: gapCloserRight, toFaceFrame: leftFace, keyText: "a", continuationMask: xiMask, applyPinyinBias: true)
    let scoreXiS = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: gapCloserRight, toFaceFrame: rightFace, keyText: "s", continuationMask: xiMask, applyPinyinBias: true)
    check(scoreXiS < scoreXiA)

    // English mode (applyPinyinBias == false) -> pure geometric distance
    let scoreEngU = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: CGPoint(x: 38.0, y: 90.0), toFaceFrame: leftFace, keyText: "u", continuationMask: emptyMask, applyPinyinBias: false)
    let scoreEngY = PinyinHitBiasSpec.effectiveGapDistance(fromAdjustedPoint: CGPoint(x: 38.0, y: 90.0), toFaceFrame: rightFace, keyText: "y", continuationMask: emptyMask, applyPinyinBias: false)
    check(scoreEngU < scoreEngY)

    // Direct face.frame hit on i/u is NEVER hijacked (checked before gap resolution in KeyboardGrid.cell(at:))
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let gridSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardGrid.swift"), encoding: .utf8)
    let kvcSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"), encoding: .utf8)
    let embSrc = try String(contentsOf: iosRoot.appendingPathComponent("EmbeddedKeyboard.swift"), encoding: .utf8)
    check(leftFace.contains(CGPoint(x: 20.0, y: 90.0)))
    check(gridSrc.contains("page.hit(point, in: regions, mask: nextPinyinMask)"))
    check(gridSrc.contains("upperRow2LetterCell"))
    check(kvcSrc.contains("class KeyboardBodyContainerView"))
    check(kvcSrc.contains("grid.snapLeftEdge"))
    check(embSrc.contains("class EmbeddedBodyContainerView"))
    check(embSrc.contains("keyboardGrid.snapLeftEdge"))
    check(embSrc.contains("hit === blurView"))
}
print("Keyboard gap precision, zero silent drop, hysteresis, edge snap & pinyin continuation tests passed")

// MARK: - 37. In-Preedit Cursor Editing, Bidirectional Offset Mapping & Marked Text Internal Cursor

do {
    // 37.1 Middle insertion: "sh|nme" + "e" -> "shenme"
    var s = PinyinSession()
    for ch in "shnme" { _ = s.send(.type(String(ch))) }
    check(s.raw == "shnme" && s.cursorOffset == 5 && s.isCursorAtEnd)
    let genBeforeMove = s.generation
    check(s.moveCursor(delta: -3))
    check(s.cursorOffset == 2 && !s.isCursorAtEnd && s.raw == "shnme" && s.generation == genBeforeMove)
    check(s.send(.type("e")).isEmpty)
    check(s.raw == "shenme" && s.cursorOffset == 3 && s.generation == genBeforeMove + 1)
    // Continue typing in middle: "she|nme" + "z" -> "sheznme", then delete removes "z"
    check(s.send(.type("z")).isEmpty)
    check(s.raw == "sheznme" && s.cursorOffset == 4)
    check(s.send(.delete).isEmpty)
    check(s.raw == "shenme" && s.cursorOffset == 3)

    // 37.2 Middle deletion: "womeng|jintian" + delete -> "womenjintian"
    var d = PinyinSession()
    for ch in "womengjintian" { _ = d.send(.type(String(ch))) }
    check(d.cursorOffset == 13)
    check(d.setCursor(6))
    check(d.cursorOffset == 6)
    let genBeforeDel = d.generation
    check(d.send(.delete).isEmpty)
    check(d.raw == "womenjintian" && d.cursorOffset == 5 && d.generation == genBeforeDel + 1)

    // 37.3 cursorOffset == 0 delete is a strict no-op (keeps composing, no host delete, no generation bump)
    check(d.setCursor(0))
    check(d.cursorOffset == 0)
    let genAtZero = d.generation
    check(!d.moveCursor(delta: -1) && d.cursorOffset == 0)
    check(d.send(.delete).isEmpty)
    check(d.composing && d.raw == "womenjintian" && d.cursorOffset == 0 && d.generation == genAtZero)
    // Inserting at index 0 prepends cleanly
    check(d.send(.type("a")).isEmpty)
    check(d.raw == "awomenjintian" && d.cursorOffset == 1)

    // 37.4 Clamping & no-op moveCursor/setCursor never increment generation
    let genClamp = d.generation
    check(d.setCursor(-5) && d.cursorOffset == 0 && d.generation == genClamp)
    check(!d.setCursor(-5) && d.cursorOffset == 0 && d.generation == genClamp)
    check(d.setCursor(999) && d.cursorOffset == d.raw.count && d.isCursorAtEnd && d.generation == genClamp)
    check(!d.moveCursor(delta: 1) && d.cursorOffset == d.raw.count && d.generation == genClamp)
    check(!d.setCursor(d.raw.count) && d.generation == genClamp)

    // 37.5 Reset clears cursorOffset to 0
    _ = d.send(.reset)
    check(!d.composing && d.raw.isEmpty && d.cursorOffset == 0 && d.isCursorAtEnd)

    // 37.6 choose() cursor behavior (at end, inside consumed prefix, after consumed prefix) & undo
    var c = PinyinSession()
    for ch in "nihao" { _ = c.send(.type(String(ch))) }
    c.receive([PinyinCandidate(text: "你", consumed: 2, last: "你", generation: c.generation)], generation: c.generation)
    // Cursor past consumed prefix: "niha|o" (4) minus 2 -> "ha|o" (2)
    check(c.setCursor(4))
    check(c.send(.pickCandidate(0)).isEmpty)
    check(c.selected == "你" && c.raw == "hao" && c.cursorOffset == 2)
    // Moving cursor to 0 after partial pick prevents undo pop on delete (no-op)
    check(c.setCursor(0))
    check(c.send(.delete).isEmpty)
    check(c.selected == "你" && c.raw == "hao" && c.cursorOffset == 0)
    // Undo immediately after partial pick when cursor wasn't moved restores full raw with cursor at end
    _ = c.send(.reset)
    for ch in "nihao" { _ = c.send(.type(String(ch))) }
    c.receive([PinyinCandidate(text: "你", consumed: 2, last: "你", generation: c.generation)], generation: c.generation)
    check(c.send(.pickCandidate(0)).isEmpty)
    check(c.selected == "你" && c.raw == "hao" && c.cursorOffset == 3)
    check(c.send(.delete).isEmpty)
    check(c.selected.isEmpty && c.raw == "nihao" && c.cursorOffset == 5 && c.isCursorAtEnd)
    // Cursor inside consumed prefix: "n|ihao" (1) <= 2 -> cursor moves to end of remaining "hao" (3)
    c.receive([PinyinCandidate(text: "你", consumed: 2, last: "你", generation: c.generation)], generation: c.generation)
    check(c.setCursor(1))
    check(c.send(.pickCandidate(0)).isEmpty)
    check(c.selected == "你" && c.raw == "hao" && c.cursorOffset == 3 && c.isCursorAtEnd)
    // Completing full raw clears cursorOffset to 0
    c.receive([PinyinCandidate(text: "好", consumed: 3, last: "好", generation: c.generation)], generation: c.generation)
    check(c.send(.pickCandidate(0)) == [.insert("你好")])
    check(!c.composing && c.cursorOffset == 0)

    // 37.7 Bidirectional mapping: multi-syllable spaces & apostrophes
    let roundTripCases = [
        "nihao",
        "womendouhenxihuan",
        "xi'an",
        "bei'jing",
        "beijing'daxue",
        "jintiantianqizhenhao",
        "a",
        "zh"
    ]
    for rawSample in roundTripCases {
        let formatted = PinyinDecoder.formatPreedit(rawSample)
        check(PinyinSession.displayCursorOffset(rawOffset: 0, in: formatted) == 0)
        check(PinyinSession.displayCursorOffset(rawOffset: rawSample.count, in: formatted) == formatted.count)
        for r in 0...rawSample.count {
            let disp = PinyinSession.displayCursorOffset(rawOffset: r, in: formatted)
            let back = PinyinSession.rawOffset(forDisplayOffset: disp, in: formatted, rawLength: rawSample.count)
            check(back == r)
        }
        check(PinyinSession.rawOffset(forDisplayOffset: -3, in: formatted, rawLength: rawSample.count) == 0)
        check(PinyinSession.rawOffset(forDisplayOffset: formatted.count + 10, in: formatted, rawLength: rawSample.count) == rawSample.count)
    }
    // Exact spot-checks for "ni hao" and "xi'an"
    check(PinyinSession.displayCursorOffset(rawOffset: 2, in: "ni hao") == 2)
    check(PinyinSession.displayCursorOffset(rawOffset: 3, in: "ni hao") == 4)
    check(PinyinSession.rawOffset(forDisplayOffset: 3, in: "ni hao", rawLength: 5) == 2) // clicking space -> syllable boundary
    check(PinyinSession.displayCursorOffset(rawOffset: 2, in: "xi'an") == 2)
    check(PinyinSession.displayCursorOffset(rawOffset: 3, in: "xi'an") == 3)
    check(PinyinSession.rawOffset(forDisplayOffset: 3, in: "xi'an", rawLength: 5) == 3)

    // fullDisplayCursorOffset & rawOffset(forFullDisplayOffset:) with selected prefix
    var p = PinyinSession()
    for ch in "nihao" { _ = p.send(.type(String(ch))) }
    p.receive([PinyinCandidate(text: "你", consumed: 2, last: "你", generation: p.generation)], generation: p.generation)
    check(p.send(.pickCandidate(0)).isEmpty)
    check(p.preedit == "你 hao")
    check(p.fullDisplayCursorOffset() == 5)
    check(p.rawOffset(forFullDisplayOffset: 0) == 0) // inside selected prefix
    check(p.rawOffset(forFullDisplayOffset: 1) == 0) // right after selected prefix
    check(p.rawOffset(forFullDisplayOffset: 2) == 0) // separator space
    check(p.rawOffset(forFullDisplayOffset: 3) == 1) // "你 h|ao"
    check(p.rawOffset(forFullDisplayOffset: 5) == 3) // "你 hao|"
    check(p.setCursor(1))
    check(p.fullDisplayCursorOffset() == 3)

    // 37.8 matchMarkedTextInternalCursor: start, middle, end, context, external clicks, empty
    check(PinyinSession.matchMarkedTextInternalCursor(before: "今天", after: "ni hao明天", markedText: "ni hao") == 0)
    check(PinyinSession.matchMarkedTextInternalCursor(before: "今天ni", after: " hao明天", markedText: "ni hao") == 2)
    check(PinyinSession.matchMarkedTextInternalCursor(before: "今天ni ", after: "hao明天", markedText: "ni hao") == 3)
    check(PinyinSession.matchMarkedTextInternalCursor(before: "今天ni hao", after: "明天", markedText: "ni hao") == 6)
    check(PinyinSession.matchMarkedTextInternalCursor(before: "", after: "xi'an", markedText: "xi'an") == 0)
    check(PinyinSession.matchMarkedTextInternalCursor(before: "xi'", after: "an", markedText: "xi'an") == 3)
    check(PinyinSession.matchMarkedTextInternalCursor(before: "xi'an", after: "", markedText: "xi'an") == 5)
    // External clicks must return nil
    check(PinyinSession.matchMarkedTextInternalCursor(before: "今", after: "天ni hao明天", markedText: "ni hao") == nil)
    check(PinyinSession.matchMarkedTextInternalCursor(before: "今天ni hao明", after: "天", markedText: "ni hao") == nil)
    check(PinyinSession.matchMarkedTextInternalCursor(before: "完全无关", after: "内容", markedText: "ni hao") == nil)
    check(PinyinSession.matchMarkedTextInternalCursor(before: "abc", after: "", markedText: "") == nil)
    // End-to-end mapping from host markedText split back into rawOffset
    if let split = PinyinSession.matchMarkedTextInternalCursor(before: "前缀你 h", after: "ao后缀", markedText: p.preedit) {
        check(split == 3)
        check(p.rawOffset(forFullDisplayOffset: split) == 1)
    } else {
        check(false)
    }

    // 37.9 Structural wiring assertions across iOS UI files
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let gridSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardGrid.swift"), encoding: .utf8)
    let barSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/CandidateBar.swift"), encoding: .utf8)
    let kvcSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"), encoding: .utf8)
    let embSrc = try String(contentsOf: iosRoot.appendingPathComponent("EmbeddedKeyboard.swift"), encoding: .utf8)
    check(!gridSrc.contains("target.stroke == .space && !composing"))
    check(!gridSrc.contains("!self.composing, self.activeTouches[track.id] === track"))
    check(gridSrc.contains("step = 14.0"))
    check(barSrc.contains("onPreeditCursorTap"))
    check(barSrc.contains("Palette.blueAccent"))
    check(kvcSrc.contains("matchMarkedTextInternalCursor"))
    check(kvcSrc.contains("fullDisplayCursorOffset"))
    check(kvcSrc.contains("handlePreeditCursorTap"))
    check(embSrc.contains("onPreeditCursorTap"))
    check(embSrc.contains("session.moveCursor(delta: delta)"))
    check(embSrc.contains("private var shouldShowInlinePreedit: Bool {\n        false\n    }"))
}
print("In-preedit cursor editing, bidirectional mapping and markedText internal cursor tests passed")

// MARK: - 38. Base Pack Sync Storage, Streaming SHA-256 Verification & PinyinWorker Hot-Swap

do {
    func sha256Hex(_ bytes: Data) -> String {
        Data(SHA256.hash(data: bytes)).map { String(format: "%02x", $0) }.joined()
    }

    func makeManifestJSON(version: String, tier: String = "full", schema: Int = 1, packs: [[String: Any]]) throws -> Data {
        try JSONSerialization.data(withJSONObject: [
            "schema": schema,
            "version": version,
            "tier": tier,
            "packs": packs
        ])
    }

    func runAsync<T>(_ op: @escaping () async throws -> T) throws -> T {
        let sem = DispatchSemaphore(value: 0)
        var outcome: Result<T, Error>!
        Task.detached {
            do {
                outcome = .success(try await op())
            } catch {
                outcome = .failure(error)
            }
            sem.signal()
        }
        sem.wait()
        return try outcome.get()
    }

    // Build > 128 KiB base-zh pack so streaming verification exercises multiple 64 KiB chunks.
    let longSuffix = String(repeating: "词", count: 24)
    let fullZhRows: [Row] = [
        ("种子词", "nihao", "nh", 100),
        ("完整词", "ceshi", "cs", 50000)
    ] + (0..<1200).map { i in
        (String(format: "%04d%@", i, longSuffix), "kuozhan", "kz", i + 1)
    }
    let seedZhBytes = pack([("种子你好", "nihao", "nh", 1000)], personal: false)
    let fullZhBytes = pack(fullZhRows, personal: false)
    check(fullZhBytes.count > 128 * 1024)

    let seedEnBytes = pack([("SeedWord", "seedword", "seedword", 1000)], personal: false)
    let fullEnBytes = pack([("FullWord", "fullword", "fullword", 5000)], personal: false)

    let seedAssocBytes = try AssocPack.encode(entries: [("今天", [("种子联想", 20000)])])
    let fullAssocBytes = try AssocPack.encode(entries: [("今天", [("完整联想", 30000)])])

    let fullZhSHA = sha256Hex(fullZhBytes)
    let fullEnSHA = sha256Hex(fullEnBytes)
    let fullAssocSHA = sha256Hex(fullAssocBytes)

    // 38.1 BasePackManifest JSON parsing & validation (valid + invalid id/sha256/bytes/path/schema/tier)
    let validPacksJSON: [[String: Any]] = [
        ["id": "base-zh", "file": "base-zh.pack", "format": "mpy1", "bytes": fullZhBytes.count, "sha256": fullZhSHA, "path": "/api/compute/ime/packs/base-zh.pack"],
        ["id": "base-en", "file": "base-en.pack", "format": "mpy1", "bytes": fullEnBytes.count, "sha256": fullEnSHA, "path": "/api/compute/ime/packs/base-en.pack"],
        ["id": "assoc-zh", "file": "assoc-zh.pack", "format": "mpa1", "bytes": fullAssocBytes.count, "sha256": fullAssocSHA, "path": "/api/compute/ime/packs/assoc-zh.pack"]
    ]
    let validManifestData = try makeManifestJSON(version: "v2-20261231", packs: validPacksJSON)
    let parsedManifest = try IMEPackStore.parseBaseManifest(from: validManifestData)
    check(parsedManifest.schema == 1 && parsedManifest.version == "v2-20261231" && parsedManifest.tier == "full")
    check(parsedManifest.packs.count == 3)
    check(parsedManifest.entry(id: "base-zh")?.bytes == fullZhBytes.count)

    // Path omitted (valid for cloud manifest)
    let noPathPacks = validPacksJSON.map { item -> [String: Any] in
        var copy = item
        copy.removeValue(forKey: "path")
        return copy
    }
    _ = try IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2-cloud", packs: noPathPacks))

    // Reject schema != 1, tier != full, version traversal, bad id, path traversal, bad format, bad sha256, oversize bytes, missing pack
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", schema: 2, packs: validPacksJSON))) == nil)
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", tier: "seed", packs: validPacksJSON))) == nil)
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "../evil", packs: validPacksJSON))) == nil)
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", packs: Array(validPacksJSON.prefix(2))))) == nil)

    var badID = validPacksJSON
    badID[0]["id"] = "evil-pack"
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", packs: badID))) == nil)

    var badFile = validPacksJSON
    badFile[0]["file"] = "../base-zh.pack"
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", packs: badFile))) == nil)

    var badPath = validPacksJSON
    badPath[0]["path"] = "/api/compute/ime/packs/../secret"
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", packs: badPath))) == nil)

    var badFormat = validPacksJSON
    badFormat[2]["format"] = "mpy1"
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", packs: badFormat))) == nil)

    var badSHA = validPacksJSON
    badSHA[1]["sha256"] = fullEnSHA.uppercased()
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", packs: badSHA))) == nil)

    var shortSHA = validPacksJSON
    shortSHA[1]["sha256"] = "abcd"
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", packs: shortSHA))) == nil)

    var hugeZh = validPacksJSON
    hugeZh[0]["bytes"] = IMEPackStore.maxBaseZhBytes + 1
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", packs: hugeZh))) == nil)

    var hugeEn = validPacksJSON
    hugeEn[1]["bytes"] = IMEPackStore.maxBaseSidecarBytes + 1
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", packs: hugeEn))) == nil)

    var hugeAssoc = validPacksJSON
    hugeAssoc[2]["bytes"] = IMEPackStore.maxBaseSidecarBytes + 1
    check((try? IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2", packs: hugeAssoc))) == nil)

    // 38.2 Streaming 64 KiB verifyPackFile (MPY1/MPA1 pass, corrupt tail past 64 KiB, bad sha, bad magic, bad size, symlink rejected)
    let baseTmp = FileManager.default.temporaryDirectory.appendingPathComponent("base-sync-test-\(UUID().uuidString)")
    let extDir = baseTmp.appendingPathComponent("external", isDirectory: true)
    let baseDir = baseTmp.appendingPathComponent("store-base", isDirectory: true)
    let seedBundleDir = baseTmp.appendingPathComponent("SeedPacks.bundle", isDirectory: true)
    try FileManager.default.createDirectory(at: extDir, withIntermediateDirectories: true)
    try FileManager.default.createDirectory(at: seedBundleDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: baseTmp) }

    let zhTemp = extDir.appendingPathComponent("base-zh.download")
    let enTemp = extDir.appendingPathComponent("base-en.download")
    let assocTemp = extDir.appendingPathComponent("assoc-zh.download")
    try fullZhBytes.write(to: zhTemp)
    try fullEnBytes.write(to: enTemp)
    try fullAssocBytes.write(to: assocTemp)

    try IMEPackStore.verifyPackFile(at: zhTemp, expectedBytes: fullZhBytes.count, expectedSHA256: fullZhSHA, format: "mpy1")
    try IMEPackStore.verifyPackFile(at: enTemp, expectedBytes: fullEnBytes.count, expectedSHA256: fullEnSHA, format: "mpy1")
    try IMEPackStore.verifyPackFile(at: assocTemp, expectedBytes: fullAssocBytes.count, expectedSHA256: fullAssocSHA, format: "mpa1")

    // Wrong magic
    check((try? IMEPackStore.verifyPackFile(at: zhTemp, expectedBytes: fullZhBytes.count, expectedSHA256: fullZhSHA, format: "mpa1")) == nil)
    check((try? IMEPackStore.verifyPackFile(at: assocTemp, expectedBytes: fullAssocBytes.count, expectedSHA256: fullAssocSHA, format: "mpy1")) == nil)
    // Wrong expected bytes
    check((try? IMEPackStore.verifyPackFile(at: zhTemp, expectedBytes: fullZhBytes.count - 1, expectedSHA256: fullZhSHA, format: "mpy1")) == nil)
    // Wrong SHA-256
    check((try? IMEPackStore.verifyPackFile(at: zhTemp, expectedBytes: fullZhBytes.count, expectedSHA256: String(repeating: "0", count: 64), format: "mpy1")) == nil)
    // Corrupt byte strictly beyond the first 64 KiB chunk
    var corruptZh = fullZhBytes
    corruptZh[70_000] ^= 0xFF
    let corruptZhURL = extDir.appendingPathComponent("corrupt-zh.pack")
    try corruptZh.write(to: corruptZhURL)
    check((try? IMEPackStore.verifyPackFile(at: corruptZhURL, expectedBytes: fullZhBytes.count, expectedSHA256: fullZhSHA, format: "mpy1")) == nil)
    // Symlink rejection
    let symURL = extDir.appendingPathComponent("sym-zh.pack")
    try FileManager.default.createSymbolicLink(at: symURL, withDestinationURL: zhTemp)
    check((try? IMEPackStore.verifyPackFile(at: symURL, expectedBytes: fullZhBytes.count, expectedSHA256: fullZhSHA, format: "mpy1")) == nil)

    // 38.3 Atomic commit (cross-dir copy + same-dir rename), commitBaseManifest last & baseManifestStamp()
    let testStore = IMEPackStore(root: nil, keychain: MemoryEnvelope(), manifestKeychain: MemoryEnvelope(), baseRoot: baseDir)
    check(testStore.baseManifestStamp().isEmpty)
    check(testStore.installedBaseManifest() == nil)
    check(testStore.installedBasePackURL(id: "base-zh") == nil)

    // Cannot commit manifest before all 3 files exist
    check((try? testStore.commitBaseManifest(parsedManifest)) == nil)

    // Cross-directory copy + verify + fsync + atomic rename
    try testStore.commitBasePackFile(id: "base-zh", tempFileURL: zhTemp, entry: parsedManifest.entry(id: "base-zh")!)
    try testStore.commitBasePackFile(id: "base-en", tempFileURL: enTemp, entry: parsedManifest.entry(id: "base-en")!)
    // Same-directory atomic rename path (simulating `.part` download inside baseDir)
    let assocPart = testStore.basePackPartURL(for: parsedManifest.entry(id: "assoc-zh")!)!
    try fullAssocBytes.write(to: assocPart)
    try testStore.commitBasePackFile(id: "assoc-zh", tempFileURL: assocPart, entry: parsedManifest.entry(id: "assoc-zh")!)
    check(!FileManager.default.fileExists(atPath: assocPart.path))

    // Before manifest.json is written, installedBaseManifest/URL must still be nil
    check(testStore.installedBaseManifest() == nil)
    check(testStore.installedBasePackURL(id: "base-zh") == nil)
    check(testStore.baseManifestStamp().isEmpty)

    try testStore.commitBaseManifest(parsedManifest)
    let stamp1 = testStore.baseManifestStamp()
    check(!stamp1.isEmpty)
    check(testStore.installedBaseManifest() == parsedManifest)
    check(testStore.hasCompleteBasePacks(for: parsedManifest))
    check(testStore.installedBasePackURL(id: "base-zh") != nil)
    check(testStore.installedBasePackURL(id: "base-en") != nil)
    check(testStore.installedBasePackURL(id: "assoc-zh") != nil)
    check(testStore.installedBasePackURL(id: "unknown") == nil)

    // 38.4 PinyinWorker hot-swap from bundled seed pack -> full override pack -> corrupt override fallback to seed
    let seedPlist: [String: Any] = [
        "CFBundleIdentifier": "com.ybbapp.mypeless.test.seed",
        "CFBundleName": "SeedPacks",
        "CFBundlePackageType": "BNDL"
    ]
    let plistData = try PropertyListSerialization.data(fromPropertyList: seedPlist, format: .xml, options: 0)
    try plistData.write(to: seedBundleDir.appendingPathComponent("Info.plist"))
    try seedZhBytes.write(to: seedBundleDir.appendingPathComponent("base-zh.pack"))
    try seedEnBytes.write(to: seedBundleDir.appendingPathComponent("base-en.pack"))
    try seedAssocBytes.write(to: seedBundleDir.appendingPathComponent("assoc-zh.pack"))
    guard let seedBundle = Bundle(url: seedBundleDir) else { fatalError("failed to open seed bundle") }

    let emptyStoreDir = baseTmp.appendingPathComponent("empty-base", isDirectory: true)
    let worker = PinyinWorker(packBundle: seedBundle)
    let loader = ExternalPackLoader(storeFactory: {
        IMEPackStore(root: nil, keychain: MemoryEnvelope(), manifestKeychain: MemoryEnvelope(), baseRoot: emptyStoreDir)
    })

    // Seed pack active before override
    var s1 = PinyinSession()
    for ch in "nihao" { _ = s1.send(.type(String(ch))) }
    let seedHits = try runAsync { try await worker.query(s1, limit: 8) }
    check(seedHits.contains { $0.text == "种子你好" })
    let seedEn = try runAsync { await worker.suggestEnglish("seedw") }
    check(seedEn.contains("SeedWord"))
    var ctxSession = PinyinSession()
    _ = ctxSession.setContextPrevious("今天")
    let seedCtx = try runAsync { try await worker.query(ctxSession, limit: 8) }
    check(seedCtx.contains { $0.text == "种子联想" })

    // Swap loader to testStore containing committed full packs
    let hotLoader = ExternalPackLoader(storeFactory: { testStore })
    _ = try runAsync {
        await hotLoader.refreshPacks(shared: true, into: worker)
    }
    let flagsAfterSwap = try runAsync { await worker.activeBaseOverrideFlags() }
    check(flagsAfterSwap.base && flagsAfterSwap.english && flagsAfterSwap.assoc)

    var s2 = PinyinSession()
    for ch in "ceshi" { _ = s2.send(.type(String(ch))) }
    let fullHits = try runAsync { try await worker.query(s2, limit: 8) }
    check(fullHits.contains { $0.text == "完整词" })
    let fullEn = try runAsync { await worker.suggestEnglish("fullw") }
    check(fullEn.contains("FullWord"))
    let fullCtx = try runAsync { try await worker.query(ctxSession, limit: 8) }
    check(fullCtx.contains { $0.text == "完整联想" })

    // Corrupt base-zh.pack header on disk and atomically bump manifest.json -> stamp changes -> safe fallback to seed packs!
    // (Runtime loads use O(1) header validation via `bundled: true` to avoid touching 46.4 MiB on every .appex cold start;
    // full streaming SHA-256 verification runs once during IMEPackStore.commitBasePackFile.)
    var tamperedZh = fullZhBytes
    tamperedZh[0] ^= 0x01
    try tamperedZh.write(to: testStore.baseDirectory!.appendingPathComponent("base-zh.pack"))
    let manifestV2 = try IMEPackStore.parseBaseManifest(from: try makeManifestJSON(version: "v2-corrupt-test", packs: validPacksJSON))
    try testStore.commitBaseManifest(manifestV2)
    let stamp2 = testStore.baseManifestStamp()
    check(stamp2 != stamp1)

    _ = try runAsync {
        await hotLoader.refreshPacks(shared: true, into: worker)
    }
    let flagsAfterFallback = try runAsync { await worker.activeBaseOverrideFlags() }
    check(!flagsAfterFallback.base && !flagsAfterFallback.english && !flagsAfterFallback.assoc)
    let fallbackHits = try runAsync { try await worker.query(s1, limit: 8) }
    check(fallbackHits.contains { $0.text == "种子你好" })
    let fallbackEn = try runAsync { await worker.suggestEnglish("seedw") }
    check(fallbackEn.contains("SeedWord"))
    let fallbackCtx = try runAsync { try await worker.query(ctxSession, limit: 8) }
    check(fallbackCtx.contains { $0.text == "种子联想" })

    // Keep unused variable warning clean
    _ = loader

    // 38.5 Structural wiring checks for LAN/cloud sync contract
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let workerSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/SharedPinyinWorker.swift"), encoding: .utf8)
    let storeSrc = try String(contentsOf: iosRoot.appendingPathComponent("IMEPackStore.swift"), encoding: .utf8)
    let embSrc = try String(contentsOf: iosRoot.appendingPathComponent("EmbeddedKeyboard.swift"), encoding: .utf8)
    let remoteSrc = try String(contentsOf: iosRoot.appendingPathComponent("RemoteInput.swift"), encoding: .utf8)
    let kvcSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"), encoding: .utf8)
    check(storeSrc.contains("isExcludedFromBackup = true"))
    check(storeSrc.contains("https://github.com/ybbapp/mypeless/releases/latest/download/"))
    check(workerSrc.contains("/api/compute/ime/packs/manifest"))
    check(workerSrc.contains("allowsExpensiveNetworkAccess = allowExpensive"))
    check(workerSrc.contains("Range"))
    check(workerSrc.contains("StreamingFileDownloader"))
    check(embSrc.contains("triggerBasePackSync"))
    check(remoteSrc.contains("embeddedKeyboard.syncBasePacks"))
    check(!kvcSrc.contains("syncBasePacks("))
    check(!kvcSrc.contains("triggerBasePackSync"))
    check(workerSrc.contains("newBase = try? MPYFile(url: baseURL, personal: false, bundled: true)"))
    check(workerSrc.contains("newEnglish = try? MPYFile(url: englishURL, personal: false, bundled: true)"))
    check(workerSrc.contains("newAssoc = try? AssocPack(url: assocURL, bundled: true)"))
}
print("Base pack manifest validation, streaming SHA-256 verification, atomic commit and PinyinWorker hot-swap tests passed")

// MARK: - 39. Embedded Keyboard Alignment with Standalone TopStripView & DrawerPanelView

do {
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let topStripSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/TopStripView.swift"), encoding: .utf8)
    let drawerSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/DrawerPanelView.swift"), encoding: .utf8)
    let embSrc = try String(contentsOf: iosRoot.appendingPathComponent("EmbeddedKeyboard.swift"), encoding: .utf8)

    // TopStripView lightweight embeddedMode keeps standalone defaults untouched
    check(topStripSrc.contains("var embeddedMode: Bool = false"))
    check(topStripSrc.contains("statusDot.isHidden = embeddedMode"))
    check(topStripSrc.contains("drawerHostPill.isHidden = true"))
    check(topStripSrc.contains("drawerTitleLabel.text = \"键盘工具\""))
    check(topStripSrc.contains("let defaultDrawerLabel = embeddedMode ? \"快捷功能\" : \"快捷功能与主机切换\""))

    // DrawerPanelView embeddedMode hides polish and keeps symmetric 2 + 3 workbench
    check(drawerSrc.contains("var embeddedMode: Bool = false"))
    check(drawerSrc.contains("polishCard.isHidden = embeddedMode"))
    check(drawerSrc.contains("let topCards = [clipboardCard, phrasesCard]"))
    check(drawerSrc.contains("let bottomCards = [oneHandedCard, numpadCard, hideCard]"))
    check(drawerSrc.contains("let effectiveFullAccess = embeddedMode ? true : hasFullAccess"))

    // EmbeddedKeyboard reuses TopStripView + DrawerPanelView directly
    check(embSrc.contains("private let topStrip = TopStripView()"))
    check(embSrc.contains("private let drawerPanel = DrawerPanelView()"))
    check(embSrc.contains("topStrip.embeddedMode = true"))
    check(embSrc.contains("drawerPanel.embeddedMode = true"))
    check(!embSrc.contains("stripContainer"))
    check(embSrc.contains("topStrip.onStartVoice = { [weak self] in self?.emitEvent([\"action\": \"voiceStart\"]) }"))
    check(embSrc.contains("topStrip.onToggleDrawer = { [weak self] in self?.toggleDrawer() }"))
    check(embSrc.contains("topStrip.setMode(.trackpad)"))
    check(embSrc.contains("topStrip.setMode(.drawer)"))
    check(embSrc.contains("topStrip.setMode(.hidden, animated: false)"))
    check(embSrc.contains("topStrip.setVoiceEnabled(!secure)"))
    check(embSrc.contains("drawerPanel.updatePhrases(supplementaryLexicon.commonPhrases(secure: secureField))"))
    check(embSrc.contains("UIPasteboard.general.string"))
    check(embSrc.contains("keyboardGrid.toggleNumpad()"))
    check(embSrc.contains("emitEvent([\"action\": \"hide\"])"))
    check(embSrc.contains("setOneHandedMode(oneHandedMode.next)"))
    check(embSrc.contains("private var shouldShowInlinePreedit: Bool {\n        false\n    }"))
    // EmbeddedKeyboard must not pull in extension-only ClipboardLinkExtractor
    check(!embSrc.contains("ClipboardLinkExtractor"))
}
print("Embedded keyboard alignment tests passed")

// MARK: - 40. OOV First-Syllable Recall, Composing Suspend/Resume, Jetsam Guards & PolishStyle Contract

do {
    // 40.1 Synthetic OOV prefix test (longest multi-syllable prefix must NOT wipe first-syllable single chars)
    let baseData = pack([
        ("中", "zhong", "z", 1_500_000),
        ("种", "zhong", "z", 85_000),
        ("重", "zhong", "z", 54_000),
        ("众", "zhong", "z", 17_000),
        ("终", "zhong", "z", 5_800),
        ("钟", "zhong", "z", 3_600),
        ("仲", "zhong", "z", 770),
        ("忠", "zhong", "z", 650),
        ("与", "yu", "y", 1_300_000),
        ("于", "yu", "y", 500_000),
        ("宇", "yu", "y", 750),
        ("个", "ge", "g", 670_000),
        ("哥", "ge", "g", 41_000),
        ("终于", "zhongyu", "zy", 120_000),
        ("忠于", "zhongyu", "zy", 12_000),
        ("炸", "zha", "z", 10_000),
        ("战", "zhan", "z", 90_000),
        ("张", "zhang", "z", 180_000),
        ("章", "zhang", "z", 40_000),
        ("三", "san", "s", 300_000),
        ("张三", "zhangsan", "zs", 20_000),
        ("风", "feng", "f", 150_000),
        ("分", "fen", "f", 180_000)
    ])
    let base = try MPYFile(data: baseData, personal: false)

    // Cold one-shot decode
    let coldDecoder = PinyinDecoder(base: base, personal: nil)
    let coldZhong = try coldDecoder.decode("zhongyuge", limit: 64)
    check(coldZhong.contains { $0.text == "终于" && $0.consumed == 7 })
    check(coldZhong.contains { $0.text == "忠于" && $0.consumed == 7 })
    check(coldZhong.contains { $0.text == "中" && $0.consumed == 5 })
    check(coldZhong.contains { $0.text == "钟" && $0.consumed == 5 })
    check(coldZhong.contains { $0.text == "仲" && $0.consumed == 5 })
    check(coldZhong.contains { $0.text == "忠" && $0.consumed == 5 })
    // Verify ordering: longestPrefix ("终于") appears before firstSyllableChars ("钟")
    if let prefixIdx = coldZhong.firstIndex(where: { $0.text == "终于" && $0.consumed == 7 }),
       let charIdx = coldZhong.firstIndex(where: { $0.text == "钟" && $0.consumed == 5 }) {
        check(prefixIdx < charIdx)
    } else {
        check(false)
    }
    // No duplicate (consumed, text) entries
    var seenPairs = Set<String>()
    for item in coldZhong {
        check(seenPairs.insert("\(item.consumed):\(item.text)").inserted)
    }

    // Sub-syllable prefix ambiguity: zhangsanfeng must retain zhang (5), NOT zha (3) or zhan (4)
    let coldZhang = try coldDecoder.decode("zhangsanfeng", limit: 64)
    check(coldZhang.contains { $0.text == "张三" && $0.consumed == 8 })
    check(coldZhang.contains { $0.text == "张" && $0.consumed == 5 })
    check(coldZhang.contains { $0.text == "章" && $0.consumed == 5 })

    // Incremental key-by-key decode (verifies SessionPrefixCache.Snapshot preserves firstSyllableChars)
    let incDecoder = PinyinDecoder(base: base, personal: nil)
    var incResult = [PinyinCandidate]()
    var typed = ""
    for ch in "zhongyuge" {
        typed.append(ch)
        incResult = try incDecoder.decode(typed, limit: 64)
    }
    check(incResult.contains { $0.text == "终于" && $0.consumed == 7 })
    check(incResult.contains { $0.text == "钟" && $0.consumed == 5 })
    check(incResult.contains { $0.text == "仲" && $0.consumed == 5 })
    check(incResult.contains { $0.text == "忠" && $0.consumed == 5 })

    // clearCache() must remain safe and not break subsequent decodes
    incDecoder.clearCache()
    let afterClear = try incDecoder.decode("zhongyuge", limit: 64)
    check(afterClear.contains { $0.text == "钟" && $0.consumed == 5 })

    // Step-by-step selection of OOV name 钟宇哥 + local UserLexiconStore learning
    var oovSession = PinyinSession()
    for ch in "zhongyuge" { _ = oovSession.send(.type(String(ch))) }
    oovSession.receive(try incDecoder.decode(oovSession.raw, generation: oovSession.generation, limit: 64), generation: oovSession.generation)
    guard let zhongIdx = oovSession.candidates.firstIndex(where: { $0.text == "钟" }) else {
        fatalError("钟 missing from zhongyuge candidates")
    }
    _ = oovSession.send(.pickCandidate(zhongIdx))
    check(oovSession.raw == "yuge")
    oovSession.receive(try incDecoder.decode(oovSession.raw, previous: oovSession.previous, generation: oovSession.generation, limit: 64), generation: oovSession.generation)
    guard let yuIdx = oovSession.candidates.firstIndex(where: { $0.text == "宇" }) else {
        fatalError("宇 missing from yuge candidates")
    }
    _ = oovSession.send(.pickCandidate(yuIdx))
    check(oovSession.raw == "ge")
    oovSession.receive(try incDecoder.decode(oovSession.raw, previous: oovSession.previous, generation: oovSession.generation, limit: 64), generation: oovSession.generation)
    guard let geIdx = oovSession.candidates.firstIndex(where: { $0.text == "哥" }) else {
        fatalError("哥 missing from ge candidates")
    }
    let commitActions = oovSession.send(.pickCandidate(geIdx))
    check(commitActions == [.insert("钟宇哥")])
    check(oovSession.lastCommit?.text == "钟宇哥")
    check(oovSession.lastCommit?.keys == "zhongyuge")

    let tmpLexDir = FileManager.default.temporaryDirectory.appendingPathComponent("mpy-oov-lex-\(UUID().uuidString)")
    try FileManager.default.createDirectory(at: tmpLexDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: tmpLexDir) }
    let lexStore = UserLexiconStore(root: tmpLexDir)
    lexStore.recordCommit(text: "钟宇哥", pinyin: "zhongyuge", prevContext: nil, secure: false)
    let learnedMatches = lexStore.learnedMatches(forPinyin: "zhongyuge", limit: 6)
    check(learnedMatches.contains { $0.text == "钟宇哥" })

    // 40.2 Real local SEED & FULL base-zh.pack regression (if present on host)
    let homeDir = FileManager.default.homeDirectoryForCurrentUser.path
    let realPacks: [(label: String, dir: String)] = [
        ("SEED", "\(homeDir)/Library/Caches/mypeless/ime/v2/seed"),
        ("FULL", "\(homeDir)/Library/Caches/mypeless/ime/v2")
    ]
    let realQueries: [(raw: String, targets: [String], firstLen: Int)] = [
        ("zhongyuge", ["钟", "仲", "忠"], 5),
        ("zhangsanfeng", ["张", "章"], 5),
        ("liujiahao", ["刘", "柳"], 3),
        ("chenzixuan", ["陈", "沉"], 4)
    ]
    for packInfo in realPacks {
        let baseURL = URL(fileURLWithPath: packInfo.dir).appendingPathComponent("base-zh.pack")
        guard FileManager.default.fileExists(atPath: baseURL.path) else { continue }
        let realBase = try MPYFile(url: baseURL, personal: false, bundled: true)
        let enURL = URL(fileURLWithPath: packInfo.dir).appendingPathComponent("base-en.pack")
        let assocURL = URL(fileURLWithPath: packInfo.dir).appendingPathComponent("assoc-zh.pack")
        let realEn = try? MPYFile(url: enURL, personal: false, bundled: true)
        let realAssoc = try? AssocPack(url: assocURL, bundled: true)
        for q in realQueries {
            let dec = PinyinDecoder(base: realBase, personal: nil, english: realEn, assoc: realAssoc)
            let cold = try dec.decode(q.raw, limit: 64)
            for t in q.targets {
                check(cold.contains { $0.text == t && $0.consumed == q.firstLen })
            }
            let incDec = PinyinDecoder(base: realBase, personal: nil, english: realEn, assoc: realAssoc)
            var inc = [PinyinCandidate]()
            var acc = ""
            for ch in q.raw {
                acc.append(ch)
                inc = try incDec.decode(acc, limit: 64)
            }
            for t in q.targets {
                check(inc.contains { $0.text == t && $0.consumed == q.firstLen })
            }
        }
    }

    // 40.3 PinyinSession.ComposingSnapshot & SuspendedComposingRecord (suspend/resume, TTL, doc mismatch)
    var srcSession = PinyinSession()
    for ch in "zhongyuge" { _ = srcSession.send(.type(String(ch))) }
    _ = srcSession.moveCursor(delta: -2) // cursor before "ge"
    let snap = srcSession.makeComposingSnapshot(lastMarkedText: srcSession.preedit)
    check(snap != nil)
    if let snap {
        let docID = UUID().uuidString
        let record = PinyinSession.SuspendedComposingRecord(documentID: docID, snapshot: snap, savedAt: 1000.0)
        // JSON round-trip (as stored in sharedDefaults)
        let encoded = try JSONEncoder().encode(record)
        let decoded = try JSONDecoder().decode(PinyinSession.SuspendedComposingRecord.self, from: encoded)
        check(decoded == record)

        // Valid resume within 30s TTL on matching document & context
        let split = decoded.matchedCursor(
            currentDocumentID: docID,
            beforeInput: "你好 " + snap.lastMarkedText,
            afterInput: "",
            hasSelection: false,
            now: 1015.0
        )
        check(split == snap.lastMarkedText.count)

        var restored = PinyinSession()
        check(restored.restore(from: decoded.snapshot))
        check(restored.raw == "zhongyuge")
        check(restored.cursorOffset == srcSession.cursorOffset)
        check(restored.preedit == srcSession.preedit)

        // Reject when TTL > 30s
        check(decoded.matchedCursor(
            currentDocumentID: docID,
            beforeInput: snap.lastMarkedText,
            afterInput: "",
            hasSelection: false,
            now: 1031.0
        ) == nil)

        // Reject when document ID differs
        check(decoded.matchedCursor(
            currentDocumentID: UUID().uuidString,
            beforeInput: snap.lastMarkedText,
            afterInput: "",
            hasSelection: false,
            now: 1005.0
        ) == nil)

        // Reject when host context no longer matches marked text
        check(decoded.matchedCursor(
            currentDocumentID: docID,
            beforeInput: "完全无关的内容",
            afterInput: "",
            hasSelection: false,
            now: 1005.0
        ) == nil)

        // Reject when there is an active selection
        check(decoded.matchedCursor(
            currentDocumentID: docID,
            beforeInput: snap.lastMarkedText,
            afterInput: "",
            hasSelection: true,
            now: 1005.0
        ) == nil)
    }

    // 40.4 Selected segments preserved on suspend/resume
    var segSession = PinyinSession()
    for ch in "zhongyuge" { _ = segSession.send(.type(String(ch))) }
    segSession.receive([PinyinCandidate(text: "钟", consumed: 5, last: "钟", generation: segSession.generation)],
                       generation: segSession.generation)
    _ = segSession.send(.pickCandidate(0))
    check(segSession.selected == "钟" && segSession.raw == "yuge")
    if let segSnap = segSession.makeComposingSnapshot(lastMarkedText: segSession.preedit) {
        var segRestored = PinyinSession()
        check(segRestored.restore(from: segSnap))
        check(segRestored.selected == "钟")
        check(segRestored.raw == "yuge")
        check(segRestored.preedit == segSession.preedit)
    } else {
        check(false)
    }

    // 40.5 Lifecycle, Jetsam & PolishStyle wiring contract checks
    let iosRoot = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
    let imeComputeSrc = try String(contentsOf: iosRoot.appendingPathComponent("IMECompute.swift"), encoding: .utf8)
    let topStripSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/TopStripView.swift"), encoding: .utf8)
    let kvcSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"), encoding: .utf8)

    // PolishStyle enum & serialization contract
    check(imeComputeSrc.contains("enum PolishStyle: String, CaseIterable, Equatable, Sendable"))
    check(imeComputeSrc.contains("case natural = \"\""))
    check(imeComputeSrc.contains("case concise = \"concise\""))
    check(imeComputeSrc.contains("case structured = \"structured\""))
    check(imeComputeSrc.contains("case rich = \"rich\""))
    check(imeComputeSrc.contains("payload.removeValue(forKey: \"polishStyle\")"))
    check(imeComputeSrc.contains("payload[\"polishStyle\"] = trimmed"))
    check(imeComputeSrc.contains("polishStyle: String = \"\""))

    // TopStripView polish style picker & revert action bar (standalone only; embeddedMode untouched)
    check(topStripSrc.contains("UILongPressGestureRecognizer"))
    check(topStripSrc.contains("minimumPressDuration = 0.26"))
    check(topStripSrc.contains("var onPolishWithStyle: ((PolishStyle) -> Void)?"))
    check(topStripSrc.contains("var onRepolishWithStyle: ((PolishStyle) -> Void)?"))
    check(topStripSrc.contains("guard !embeddedMode, polishVisible else { return }"))
    check(topStripSrc.contains("func setRevertToRawVisible(_ visible: Bool, appliedStyle: PolishStyle = .natural, sameText: Bool = false)"))
    check(topStripSrc.contains("TopStripButtonGeometry.compute("))
    check(!topStripSrc.contains("polishButton.center = CGPoint(x: rightEdge - btnSize / 2, y: topY + h / 2)"))
    check(topStripSrc.contains("polishButton.center = CGPoint(x: geom.polishFrameInIdleContainer.midX, y: geom.polishFrameInIdleContainer.midY)"))
    check(kvcSrc.contains("allowSameText: true"))

    // KeyboardViewController lifecycle & memory warning guards
    check(kvcSrc.contains("override func didReceiveMemoryWarning()"))
    check(kvcSrc.contains("NSExtensionHostWillResignActive"))
    check(kvcSrc.contains("NSExtensionHostDidBecomeActive"))
    check(kvcSrc.contains("verifyAndRecoverGeometry()"))
    check(kvcSrc.contains("restoreSuspendedComposingIfValid"))
    check(kvcSrc.contains("repolishFromRevert(style:"))
}
print("OOV recall, composing suspend/resume, Jetsam guards and PolishStyle tests passed")

do {
    check(TopStripStateMachine.visibleSlots(for: .textPolishing) == [.textPolishing])
    let modes: [TopStripMode] = [.idle, .clipboard, .autofill, .textPolishing, .voice]
    for mode in modes {
        for embedded in [false, true] {
            for picker in [false, true] {
                for revert in [false, true] {
                    let overlay = mode.standaloneOverlay(embedded: embedded, picker: picker, revert: revert)
                    let idle = mode == .idle || mode == .clipboard || mode == .autofill
                    check(overlay == (!embedded && ((picker && idle) || (revert && mode == .idle))))
                    let anchor = mode.effectiveAnchorState(overlay: overlay)
                    check(anchor.showLeft == (idle && !overlay))
                    check(anchor.showRight == (idle && !overlay))
                    check(!anchor.leftFlat && !anchor.rightCircular && !anchor.isComposing)
                }
            }
        }
    }
    for width: CGFloat in [320, 375, 390, 393, 430, 568, 667, 844, 1024] {
        for height: CGFloat in [34, 36, 38, 44, 46] {
            let size = TopStripButtonGeometry.compute(stripWidth: width, totalHeight: height, topInset: 0,
                                                      isIdleFamily: true, polishVisible: true).btnSize
            for kind in [TopStripPolishBarGeometry.Kind.picker, .revert, .processing] {
                let bar = TopStripPolishBarGeometry(kind: kind, width: width, height: height, btnSize: size)
                check(bar.close.maxX == width - 10 && bar.close.width == size && bar.close.height == size)
                check(abs(bar.close.minX - bar.track.maxX - 6) < 0.001)
                check(bar.track.height == size && bar.track.midY == height / 2 && bar.track.width > 0)
                if kind == .revert {
                    check(bar.raw.minX == 10 && bar.raw.width >= 58 && bar.raw.width <= 66)
                    check(abs(bar.track.minX - bar.raw.maxX - 6) < 0.001)
                } else {
                    check(bar.track.minX == 10 && bar.spark.width == 22)
                }
                if kind == .processing {
                    check(bar.segments.isEmpty && bar.label.minX > bar.spark.maxX)
                    check(bar.label.width >= 7 * 13 && bar.label.maxX <= bar.track.width)
                    continue
                }
                check(bar.segments.count == (kind == .picker ? 4 : 3))
                var cursor: CGFloat = kind == .picker ? bar.spark.maxX : 3
                for (index, frame) in bar.segments.enumerated() {
                    check(abs(frame.minX - cursor) < 0.001)
                    check(frame.minY == 3 && frame.maxY == size - 3 && frame.height >= 16)
                    let structured = index == bar.segments.count - 2
                    check(frame.width >= (structured ? 3 : 2) * 12.5 + 6)
                    check(abs(frame.width / bar.segments[0].width - (structured ? 1.28 : 1)) < 0.001)
                    cursor = frame.maxX + 2.5
                }
                check(abs(bar.segments.last!.maxX - bar.track.width + 3) < 0.001)
            }
        }
    }
}
print("Inline polish slots, overlay anchors and segmented bar geometry tests passed")

// MARK: - 41. TopStripButtonGeometry Coordinate Invariants & Explicit Same-Text Polish Bar

do {
    let cases: [(topInset: CGFloat, stripHeight: CGFloat, expectCompact: Bool, width: CGFloat)] = [
        (0, 38, true, 844),   // landscape compact
        (0, 36, true, 667),   // SE landscape compact
        (2, 44, false, 390),  // portrait heightPreset = .compact
        (2, 34, true, 1024),  // iPad landscape compact
        (2, 36, true, 1024),  // iPad landscape standard
        (6, 46, false, 390),  // portrait standard (v0.3.218 regression case)
        (6, 46, false, 320),  // narrow iPhone portrait
        (6, 46, false, 430)   // Pro Max portrait
    ]
    for c in cases {
        let totalH = c.topInset + c.stripHeight
        for voiceW in [CGFloat(36), CGFloat(98)] {
            let geom = TopStripButtonGeometry.compute(
                stripWidth: c.width,
                totalHeight: totalH,
                topInset: c.topInset,
                isIdleFamily: true,
                polishVisible: true,
                voiceWidth: voiceW
            )
            check(geom.compact == c.expectCompact)
            // Strict TopStripView coordinate equality across all three anchor buttons
            let d = geom.drawerFrame
            let v = geom.voiceFrame
            let p = geom.polishFrameInTopStrip
            check(abs(d.minY - v.minY) < 0.001)
            check(abs(d.minY - p.minY) < 0.001)
            check(abs(d.midY - v.midY) < 0.001)
            check(abs(d.midY - p.midY) < 0.001)
            check(abs(d.maxY - v.maxY) < 0.001)
            check(abs(d.maxY - p.maxY) < 0.001)
            check(abs(d.height - geom.btnSize) < 0.001)
            check(abs(v.height - geom.btnSize) < 0.001)
            check(abs(p.height - geom.btnSize) < 0.001)
            // Must never overflow top strip bottom or top inset band
            check(d.minY >= c.topInset)
            check(v.minY >= c.topInset)
            check(p.minY >= c.topInset)
            check(d.maxY <= totalH)
            check(v.maxY <= totalH)
            check(p.maxY <= totalH)
            // Idle container local frame must stay within [0, stripHeight]
            check(geom.polishFrameInIdleContainer.minY >= 0)
            check(geom.polishFrameInIdleContainer.maxY <= c.stripHeight)
            check(geom.polishFrameInIdleContainer.offsetBy(dx: 0, dy: c.topInset) == p)
            // Strict non-overlapping horizontal order: drawer < voice < polish
            check(d.maxX < v.minX)
            check(v.maxX < p.minX)
            check(abs((p.minX - v.maxX) - TopStripButtonGeometry.polishVoiceGap) < 0.001)
        }
        // When polish is hidden, voice aligns strictly to right edge
        let noPolish = TopStripButtonGeometry.compute(
            stripWidth: c.width,
            totalHeight: totalH,
            topInset: c.topInset,
            isIdleFamily: true,
            polishVisible: false,
            voiceWidth: 96
        )
        check(abs(noPolish.voiceFrame.maxX - (c.width - TopStripButtonGeometry.horizontalPadding)) < 0.001)
        check(abs(noPolish.drawerFrame.midY - noPolish.voiceFrame.midY) < 0.001)
    }

    // Explicit text polish returning identical text still keeps post-polish direction bar alive
    let docID = UUID()
    let now: TimeInterval = 1200.0
    let sample = "OOV 人名随便拼（双端）：直接打"
    // Voice dictation auto-polish (allowSameText default false) still suppresses identical result
    check(RevertToRawState.make(
        finalText: sample,
        rawText: sample,
        polished: false,
        aiModel: "GPT-6 Luna",
        documentID: docID,
        now: now
    ) == nil)
    check(RevertToRawState.make(
        finalText: sample,
        rawText: sample,
        polished: true,
        aiModel: "GPT-6 Luna",
        documentID: docID,
        now: now
    ) == nil)
    // Explicit text polish (allowSameText: true) keeps action bar even when result == raw
    let sameState = RevertToRawState.make(
        finalText: sample,
        rawText: sample,
        polished: false,
        aiModel: "GPT-6 Luna",
        documentID: docID,
        now: now,
        allowSameText: true,
        appliedStyleRaw: ""
    )!
    check(sameState.isSameText)
    check(sameState.appliedStyleRaw == "")
    check(!sameState.isExpired(now: now + 5.9))
    check(sameState.isExpired(now: now + 6.0))
    // Re-polish guard still validates document & cursor suffix for same-text state
    let resolvedSame = sameState.resolveRevert(
        currentDocumentID: docID,
        beforeInput: "前文" + sample,
        hasSelection: false,
        now: now + 1.0
    )
    check(resolvedSame?.deleteCount == sample.count && resolvedSame?.replacement == sample)
    check(sameState.resolveRevert(
        currentDocumentID: UUID(),
        beforeInput: sample,
        hasSelection: false,
        now: now + 1.0
    ) == nil)
    // Different text with allowSameText: true sets isSameText == false and preserves appliedStyleRaw
    let diffState = RevertToRawState.make(
        finalText: "更精简的表达",
        rawText: sample,
        polished: true,
        aiModel: "GPT-6 Luna",
        documentID: docID,
        now: now,
        allowSameText: true,
        appliedStyleRaw: "concise"
    )!
    check(!diffState.isSameText)
    check(diffState.appliedStyleRaw == "concise")
    // Empty raw or empty final is always rejected even with allowSameText: true
    check(RevertToRawState.make(
        finalText: sample,
        rawText: "  ",
        polished: false,
        aiModel: "GPT-6 Luna",
        documentID: docID,
        now: now,
        allowSameText: true
    ) == nil)
    check(RevertToRawState.make(
        finalText: "",
        rawText: sample,
        polished: false,
        aiModel: "GPT-6 Luna",
        documentID: docID,
        now: now,
        allowSameText: true
    ) == nil)
}
print("TopStripButtonGeometry coordinate invariants and explicit same-text polish bar tests passed")

// MARK: - 41. MLM1 LanguageModelPack (Zero-Copy mmap + Go Golden Vectors + Viterbi 2/3-gram Fusion)

private func quantizeLMProb(_ log10Val: Double) -> Int16 {
    let scaled = (log10Val * Double(LanguageModelPack.probScale)).rounded(.toNearestOrAwayFromZero)
    if scaled < -32767 { return -32767 }
    if scaled > 0 { return 0 }
    return Int16(scaled)
}

private func buildMLM1(
    unkProb: Double = -6.272,
    unigrams: [(text: String, prob: Double, bo: Double)],
    bigrams: [(w1: Int, w2: Int, prob: Double, bo: Double)] = [],
    trigrams: [(w1: Int, w2: Int, w3: Int, prob: Double)] = []
) -> Data {
    func align4(_ n: Int) -> Int { (n + 3) & ~3 }
    func appendLE<T: FixedWidthInteger>(_ val: T, to data: inout Data) {
        var le = val.littleEndian
        withUnsafeBytes(of: &le) { data.append(contentsOf: $0) }
    }

    let indexed = unigrams.enumerated().map { (orig: $0.offset, text: $0.element.text, probQ: quantizeLMProb($0.element.prob), boQ: quantizeLMProb($0.element.bo)) }
        .sorted { $0.text.utf8.lexicographicallyPrecedes($1.text.utf8) }
    var remap = [Int](repeating: 0, count: indexed.count)
    for (newIdx, item) in indexed.enumerated() {
        remap[item.orig] = newIdx
    }

    var pool = Data()
    var textOffsets = [UInt32]()
    for item in indexed {
        textOffsets.append(UInt32(pool.count))
        pool.append(contentsOf: item.text.utf8)
    }
    let poolBytes = align4(pool.count)
    if poolBytes > pool.count {
        pool.append(Data(count: poolBytes - pool.count))
    }

    let canonBg = bigrams.map { (w1: UInt32(remap[$0.w1]), w2: UInt32(remap[$0.w2]), probQ: quantizeLMProb($0.prob), boQ: quantizeLMProb($0.bo)) }
        .sorted { ($0.w1, $0.w2) < ($1.w1, $1.w2) }
    var bgStarts = [UInt32](repeating: 0, count: indexed.count + 1)
    var cur = 0
    for w1 in 0..<indexed.count {
        bgStarts[w1] = UInt32(cur)
        while cur < canonBg.count && Int(canonBg[cur].w1) == w1 { cur += 1 }
    }
    bgStarts[indexed.count] = UInt32(canonBg.count)

    func findBg(_ w1: UInt32, _ w2: UInt32) -> UInt32 {
        let lo = Int(bgStarts[Int(w1)]), hi = Int(bgStarts[Int(w1) + 1])
        for i in lo..<hi where canonBg[i].w2 == w2 { return UInt32(i) }
        preconditionFailure("missing bigram parent")
    }

    let canonTg = trigrams.map { (bgIdx: findBg(UInt32(remap[$0.w1]), UInt32(remap[$0.w2])), w3: UInt32(remap[$0.w3]), probQ: quantizeLMProb($0.prob)) }
        .sorted { ($0.bgIdx, $0.w3) < ($1.bgIdx, $1.w3) }

    var tpBgIdx = [UInt32]()
    var tpTgStart = [UInt32]()
    var tpBoQ = [Int16]()
    var tgCursor = 0
    for bIdx in 0..<canonBg.count {
        let hasTG = tgCursor < canonTg.count && Int(canonTg[tgCursor].bgIdx) == bIdx
        if canonBg[bIdx].boQ == 0 && !hasTG { continue }
        tpBgIdx.append(UInt32(bIdx))
        tpTgStart.append(UInt32(tgCursor))
        tpBoQ.append(canonBg[bIdx].boQ)
        while tgCursor < canonTg.count && Int(canonTg[tgCursor].bgIdx) == bIdx { tgCursor += 1 }
    }
    tpTgStart.append(UInt32(canonTg.count))

    let vCount = indexed.count
    let bCount = canonBg.count
    let pCount = tpBgIdx.count
    let tCount = canonTg.count
    let totalSize = 96
        + (vCount + 1) * 16
        + poolBytes
        + bCount * 4
        + align4(bCount * 2)
        + pCount * 4
        + (pCount + 1) * 4
        + align4(pCount * 2)
        + tCount * 4
        + align4(tCount * 2)

    var out = Data()
    out.reserveCapacity(totalSize)
    out.append(contentsOf: "MLM1".utf8)
    appendLE(UInt16(1), to: &out)
    appendLE(UInt16(0), to: &out)
    appendLE(UInt32(totalSize), to: &out)
    appendLE(UInt32(vCount), to: &out)
    appendLE(UInt32(bCount), to: &out)
    appendLE(UInt32(pCount), to: &out)
    appendLE(UInt32(tCount), to: &out)
    appendLE(UInt32(poolBytes), to: &out)
    appendLE(UInt16(bitPattern: LanguageModelPack.probScale), to: &out)
    appendLE(UInt16(bitPattern: quantizeLMProb(unkProb)), to: &out)
    out.append(Data(count: 28)) // reserved 36..<64
    out.append(Data(count: 32)) // sha256 placeholder 64..<96

    for (i, item) in indexed.enumerated() {
        appendLE(textOffsets[i], to: &out)
        appendLE(UInt16(item.text.utf8.count), to: &out)
        appendLE(UInt16(0), to: &out)
        appendLE(UInt16(bitPattern: item.probQ), to: &out)
        appendLE(UInt16(bitPattern: item.boQ), to: &out)
        appendLE(bgStarts[i], to: &out)
    }
    // Sentinel row V
    out.append(Data(count: 12))
    appendLE(UInt32(bCount), to: &out)

    out.append(pool)
    for bg in canonBg { appendLE(bg.w2, to: &out) }
    for bg in canonBg { appendLE(UInt16(bitPattern: bg.probQ), to: &out) }
    if bCount & 1 == 1 { out.append(Data(count: 2)) }
    for idx in tpBgIdx { appendLE(idx, to: &out) }
    for st in tpTgStart { appendLE(st, to: &out) }
    for bo in tpBoQ { appendLE(UInt16(bitPattern: bo), to: &out) }
    if pCount & 1 == 1 { out.append(Data(count: 2)) }
    for tg in canonTg { appendLE(tg.w3, to: &out) }
    for tg in canonTg { appendLE(UInt16(bitPattern: tg.probQ), to: &out) }
    if tCount & 1 == 1 { out.append(Data(count: 2)) }

    precondition(out.count == totalSize)
    let digest = Data(SHA256.hash(data: out))
    out.replaceSubrange(64..<96, with: digest)
    return out
}

do {
    // Golden vector test matching Go internal/imepack/lm_test.go::TestMLM1GoldenRoundTripAndFormulas bit-for-bit!
    let mlmData = buildMLM1(
        unkProb: -6.272,
        unigrams: [
            (text: "真好", prob: -3.2, bo: -0.1), // orig 0
            (text: "今天", prob: -2.0, bo: -0.4), // orig 1
            (text: "天气", prob: -2.5, bo: -0.3), // orig 2
            (text: "真号", prob: -4.0, bo: 0.0),  // orig 3
            (text: "下雨", prob: -3.5, bo: -0.2)  // orig 4
        ],
        bigrams: [
            (w1: 1, w2: 2, prob: -1.0, bo: -0.5),
            (w1: 2, w2: 0, prob: -1.5, bo: 0.0),
            (w1: 2, w2: 3, prob: -3.8, bo: -0.1),
            (w1: 1, w2: 4, prob: -2.5, bo: -0.25)
        ],
        trigrams: [
            (w1: 1, w2: 2, w3: 0, prob: -0.3)
        ]
    )
    let tmpDir = FileManager.default.temporaryDirectory.appendingPathComponent("mlm1-test-\(UUID().uuidString)", isDirectory: true)
    try FileManager.default.createDirectory(at: tmpDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: tmpDir) }
    let lmFileURL = tmpDir.appendingPathComponent("lm-zh.pack")
    try mlmData.write(to: lmFileURL)

    // O(1) mmap open (`verifyFull: false`) & full verified open (`verifyFull: true`)
    let lm = try LanguageModelPack(url: lmFileURL, verifyFull: false)
    check(lm.isMemoryMapped)
    check(lm.unigramCount == 5 && lm.bigramCount == 4 && lm.tgParentCount == 3 && lm.trigramCount == 1)
    check(lm.probScale == 3000 && lm.unkProbQ == -18816)
    let lmFull = try LanguageModelPack(url: lmFileURL, verifyFull: true)
    check(lmFull.sha == lm.sha)
    check(LanguageModelPack.readHeaderSHA(at: lmFileURL) == lm.sha)

    let wToday = lm.wordID("今天")!
    let wWeather = lm.wordID("天气")!
    let wGood = lm.wordID("真好")!
    let wBad = lm.wordID("真号")!
    let wRain = lm.wordID("下雨")!
    check(lm.wordText(wToday) == "今天")
    check(lm.wordID("不存在") == nil && lm.wordID("") == nil)

    // Exact Go golden assertions
    check(lm.score2Q(wToday, wWeather) == -3000)
    check(lm.transitionBoost(prev: wToday, cur: wWeather) == 448)
    check(lm.score2Q(wToday, wRain) == -7500)
    check(lm.transitionBoost(prev: wToday, cur: wRain) == 280)
    check(lm.score2Q(wToday, wGood) == -10800)
    check(lm.transitionBoost(prev: wToday, cur: wGood) == 156)
    check(lm.score3Q(wToday, wWeather, wGood) == -900)
    check(lm.trigramDelta(prev2: wToday, prev1: wWeather, cur: wGood) == 254)
    check(lm.score3Q(wToday, wWeather, wBad) == -12900)
    check(lm.trigramDelta(prev2: wToday, prev1: wWeather, cur: wBad) == -106)
    // Negative non-exact floor division (-21.2 -> -22, NOT -21)
    check(lm.trigramDelta(prev2: wWeather, prev1: wBad, cur: wToday) == -22)
    // Zero-bo parent backoff & missing bigram backoff
    check(lm.score3Q(wWeather, wGood, wToday) == lm.score2Q(wGood, wToday))
    check(lm.trigramDelta(prev2: wWeather, prev1: wGood, cur: wToday) == 0)
    check(lm.score3Q(wGood, wWeather, wRain) == lm.score2Q(wWeather, wRain))
    check(lm.trigramDelta(prev2: wGood, prev1: wWeather, cur: wRain) == 0)
    // OOV bounds
    check(lm.transitionBoost(prev: 999_999, cur: wToday) == 0)
    check(lm.trigramDelta(prev2: 999_999, prev1: wToday, cur: wWeather) == 0)

    // Clamping bounds test
    let clampData = buildMLM1(
        unkProb: -6.0,
        unigrams: [
            (text: "a", prob: -6.0, bo: -2.0),
            (text: "b", prob: -6.0, bo: -2.0),
            (text: "c", prob: -6.0, bo: -2.0)
        ],
        bigrams: [
            (w1: 0, w2: 1, prob: 0.0, bo: -4.0),
            (w1: 1, w2: 2, prob: -6.0, bo: -0.01)
        ],
        trigrams: [
            (w1: 0, w2: 1, w3: 2, prob: 0.0)
        ]
    )
    let lmClamp = try LanguageModelPack(data: clampData, verifyFull: true)
    check(lmClamp.transitionBoost(prev: 0, cur: 1) == 560)
    check(lmClamp.transitionBoost(prev: 1, cur: 2) == 0)
    check(lmClamp.trigramDelta(prev2: 0, prev1: 1, cur: 2) == 384)
    check(lmClamp.trigramDelta(prev2: 0, prev1: 1, cur: 0) == -256)

    // Corrupted SHA fails verifyFull=true, passes O(1) verifyFull=false
    var badSHA = mlmData
    badSHA[64] ^= 0x01
    var caughtBadSHA = false
    do { _ = try LanguageModelPack(data: badSHA, verifyFull: true) } catch { caughtBadSHA = true }
    check(caughtBadSHA)
    _ = try LanguageModelPack(data: badSHA, verifyFull: false)

    // Odd B/P/T alignment padding check (non-zero pad byte rejected)
    let oddData = buildMLM1(
        unkProb: -6.0,
        unigrams: [(text: "甲", prob: -1.0, bo: -0.1), (text: "乙", prob: -1.2, bo: -0.1), (text: "丙", prob: -1.3, bo: 0.0)],
        bigrams: [(w1: 0, w2: 1, prob: -0.4, bo: -0.2)],
        trigrams: [(w1: 0, w2: 1, w3: 2, prob: -0.1)]
    )
    _ = try LanguageModelPack(data: oddData, verifyFull: true)
    var badPad = oddData
    badPad[badPad.count - 1] = 0x77 // T=1 odd pad byte
    var caughtPad = false
    do { _ = try LanguageModelPack(data: badPad, verifyFull: false) } catch { caughtPad = true }
    check(caughtPad)

    // Viterbi 2-gram + 3-gram disambiguation test:
    // Without LM, "真号" has higher unigram freq (4000) than "真好" (1000), so "今天天气真号" wins.
    // With LM, strong 3-gram ("今天", "天气", "真好") + 2-gram ("天气", "真好") flips winner to "今天天气真好"!
    let sentRows: [Row] = [
        ("今天", "jintian", "jt", 5000),
        ("天气", "tianqi", "tq", 5000),
        ("真好", "zhenhao", "zh", 1000),
        ("真号", "zhenhao", "zh", 4000)
    ]
    let sentPack = try MPYFile(data: pack(sentRows), personal: false)
    let decNoLM = PinyinDecoder(base: sentPack, personal: nil, lm: nil)
    let candsNoLM = try decNoLM.decode("jintiantianqizhenhao")
    check(candsNoLM.first?.text == "今天天气真号")

    let decWithLM = PinyinDecoder(base: sentPack, personal: nil, lm: lm)
    let candsWithLM = try decWithLM.decode("jintiantianqizhenhao")
    check(candsWithLM.first?.text == "今天天气真好")

    // Verify PinyinWorker caches decoder key with ObjectIdentifier(lm) and hot-swaps cleanly
    let lmWorker = PinyinWorker()
    let lmWorkerSem = DispatchSemaphore(value: 0)
    var lmWorkerErr: Error?
    Task {
        do {
            await lmWorker.installExternalPacks(baseOverride: (base: sentPack, english: nil, assoc: nil), lmOverride: .some(nil))
            var s = PinyinSession()
            for ch in "jintiantianqizhenhao" { _ = s.send(.type(String(ch))) }
            let before = try await lmWorker.query(s, limit: 16)
            check(before.first?.text == "今天天气真号")
            let hasBefore = await lmWorker.hasActiveLMOverride()
            check(!hasBefore)

            await lmWorker.installExternalPacks(lmOverride: .some(lm))
            let hasAfter = await lmWorker.hasActiveLMOverride()
            check(hasAfter)
            let after = try await lmWorker.query(s, limit: 16)
            check(after.first?.text == "今天天气真好")
        } catch {
            lmWorkerErr = error
        }
        lmWorkerSem.signal()
    }
    check(lmWorkerSem.wait(timeout: .now() + 5.0) == .success && lmWorkerErr == nil)
}
print("MLM1 LanguageModelPack zero-copy mmap, Go golden formulas & Viterbi 3-gram fusion tests passed")

// MARK: - 42. optional_packs Compat, LAN User Domains, O(1) imeDictStatus & sync-meta Tests

do {
    let tmpRoot = FileManager.default.temporaryDirectory.appendingPathComponent("ime-domains-status-\(UUID().uuidString)", isDirectory: true)
    let baseDir = tmpRoot.appendingPathComponent("base", isDirectory: true)
    let domainsDir = tmpRoot.appendingPathComponent("domains", isDirectory: true)
    let lexDir = tmpRoot.appendingPathComponent("lexicon", isDirectory: true)
    try FileManager.default.createDirectory(at: baseDir, withIntermediateDirectories: true)
    try FileManager.default.createDirectory(at: domainsDir, withIntermediateDirectories: true)
    defer { try? FileManager.default.removeItem(at: tmpRoot) }

    final class MemStorage: IMEEnvelopeStorage {
        var bytes: Data?
        func read() throws -> Data? { bytes }
        func write(_ data: Data) throws { bytes = data }
        func remove() throws { bytes = nil }
    }

    let store = IMEPackStore(
        root: tmpRoot,
        keychain: MemStorage(),
        manifestKeychain: MemStorage(),
        domainsRoot: domainsDir,
        baseRoot: baseDir
    )

    // Verify cloud URL priority
    check(IMEPackStore.cloudPrimaryBaseURL == "https://github.com/ybbapp/mypeless/releases/download/ime-packs-latest/")
    check(IMEPackStore.cloudFallbackBaseURL == "https://github.com/ybbapp/mypeless/releases/latest/download/")
    check(IMEPackStore.cloudBaseURLs == [IMEPackStore.cloudPrimaryBaseURL, IMEPackStore.cloudFallbackBaseURL])

    // Build core 3 packs + optional lm-zh.pack
    let zhData = pack([("中国", "zhongguo", "zg", 500), ("中文", "zhongwen", "zw", 400), ("你好", "nihao", "nh", 300)])
    let enData = pack([("hello", "hello", "h", 100)])
    let assocData = try AssocPack.encode(entries: [(source: "你好", targets: [("世界", 100)])])
    let lmData = buildMLM1(
        unigrams: [(text: "中国", prob: -2.0, bo: -0.2), (text: "中文", prob: -2.5, bo: 0.0)],
        bigrams: [(w1: 0, w2: 1, prob: -1.0, bo: 0.0)]
    )
    func sha256Hex(_ d: Data) -> String { Data(SHA256.hash(data: d)).map { String(format: "%02x", $0) }.joined() }

    let zhEntry = BasePackEntry(id: "base-zh", file: "base-zh.pack", format: "mpy1", bytes: zhData.count, sha256: sha256Hex(zhData), path: "/api/compute/ime/packs/base-zh.pack")
    let enEntry = BasePackEntry(id: "base-en", file: "base-en.pack", format: "mpy1", bytes: enData.count, sha256: sha256Hex(enData), path: "/api/compute/ime/packs/base-en.pack")
    let assocEntry = BasePackEntry(id: "assoc-zh", file: "assoc-zh.pack", format: "mpa1", bytes: assocData.count, sha256: sha256Hex(assocData), path: "/api/compute/ime/packs/assoc-zh.pack")
    let lmEntry = BasePackEntry(id: "lm-zh", file: "lm-zh.pack", format: "mlm1", bytes: lmData.count, sha256: sha256Hex(lmData), path: "/api/compute/ime/packs/lm-zh.pack")

    // Legacy 3-pack manifest (without optional_packs) parses cleanly
    let legacyManifest = BasePackManifest(schema: 1, version: "v2-legacy000001", tier: "full", packs: [zhEntry, enEntry, assocEntry])
    let legacyJSON = try JSONEncoder().encode(legacyManifest)
    let parsedLegacy = try IMEPackStore.parseBaseManifest(from: legacyJSON)
    check(parsedLegacy.optionalPacks == nil && parsedLegacy.packs.count == 3)

    // New manifest with optional_packs parses cleanly, while 4 packs in `packs` MUST fail!
    let newManifest = BasePackManifest(schema: 1, version: "v2-modern000001", tier: "full", packs: [zhEntry, enEntry, assocEntry], optionalPacks: [lmEntry])
    let newJSON = try JSONEncoder().encode(newManifest)
    let parsedNew = try IMEPackStore.parseBaseManifest(from: newJSON)
    check(parsedNew.optionalEntry(id: "lm-zh") == lmEntry && parsedNew.packs.count == 3)

    let broken4Pack = BasePackManifest(schema: 1, version: "v2-broken000001", tier: "full", packs: [zhEntry, enEntry, assocEntry, lmEntry])
    check(!broken4Pack.isValid)

    // O(1) word count & seed status BEFORE installing full packs
    let lexStore = UserLexiconStore(root: lexDir)
    lexStore.recordCommit(text: "向量库", pinyin: "xiangliangku", prevContext: nil, secure: false)
    lexStore.recordCommit(text: "向量库", pinyin: "xiangliangku", prevContext: nil, secure: false)
    check(lexStore.wordCount() == 1 && lexStore.unsyncedWordCount() == 1)

    let seedZhURL = tmpRoot.appendingPathComponent("seed-base-zh.pack")
    try zhData.write(to: seedZhURL)
    check(IMEPackStore.readMPY1WordCount(at: seedZhURL) == 3)
    let seedStatus = store.dictStatusSnapshot(bundledBaseZhURL: seedZhURL, lexiconStore: lexStore, syncing: false)
    check(seedStatus["tier"] as? String == "seed")
    check(seedStatus["version"] as? String == "seed")
    check(seedStatus["wordCountEstimate"] as? Int == 3)
    check(seedStatus["lmInstalled"] as? Bool == false)
    check(seedStatus["lmVersion"] as? String == "")
    check(seedStatus["personalCount"] as? Int == 1)
    check(seedStatus["domainCount"] as? Int == 0)
    check(seedStatus["syncing"] as? Bool == false)
    check(seedStatus["lastSyncAt"] as? Int64 == 0)
    check(seedStatus["lastSyncSource"] as? String == "seed")
    check(seedStatus["lastError"] as? String == "")

    // Commit core 3 packs + optional lm-zh.pack + sync-meta.json
    let tmpZh = baseDir.appendingPathComponent("base-zh.pack.part")
    let tmpEn = baseDir.appendingPathComponent("base-en.pack.part")
    let tmpAssoc = baseDir.appendingPathComponent("assoc-zh.pack.part")
    let tmpLM = baseDir.appendingPathComponent("lm-zh.pack.part")
    try zhData.write(to: tmpZh)
    try enData.write(to: tmpEn)
    try assocData.write(to: tmpAssoc)
    try lmData.write(to: tmpLM)
    try store.commitBasePackFile(id: "base-zh", tempFileURL: tmpZh, entry: zhEntry)
    try store.commitBasePackFile(id: "base-en", tempFileURL: tmpEn, entry: enEntry)
    try store.commitBasePackFile(id: "assoc-zh", tempFileURL: tmpAssoc, entry: assocEntry)
    try store.commitBasePackFile(id: "lm-zh", tempFileURL: tmpLM, entry: lmEntry)
    try store.commitBaseManifest(newManifest)
    store.writeSyncMeta(BaseSyncMeta(lastSyncAt: 1_735_689_600_000, lastSyncSource: "lan", lastError: ""))

    // Verify LAN User Domains validation, priority (user-* FIRST up to 4), and clean pruning
    check(IMEPackStore.validUserDomainID("user-medical-1"))
    check(!IMEPackStore.validUserDomainID("user-"))
    check(!IMEPackStore.validUserDomainID("tech-ai-dev"))
    check(!IMEPackStore.validUserDomainID("user-Upper"))
    check(!IMEPackStore.validUserDomainID("user-" + String(repeating: "a", count: 49)))

    let u1Data = pack([("心肌梗死", "xinjigengsi", "xjgs", 500)])
    let u2Data = pack([("核磁共振", "hecigongzhen", "hcgz", 500)])
    let r1Data = pack([("大模型", "damoxing", "dmx", 500)])
    let r2Data = pack([("微调", "weitiao", "wt", 500)])
    let r3Data = pack([("量化", "lianghua", "lh", 500)])

    // Register 3 recommended packs via host RPC contract first, then install domain packs
    let srcID = String(repeating: "a", count: 32)
    _ = try store.call(["op": "select", "source": srcID, "epoch": "1"])
    _ = try store.call([
        "op": "recommend", "source": srcID, "epoch": "1",
        "packs": [
            ["id": "tech-ai", "rev": "1", "bytes": r1Data.count, "sha": sha256Hex(r1Data), "url": "https://example.com/tech-ai.pack"],
            ["id": "tech-ml", "rev": "1", "bytes": r2Data.count, "sha": sha256Hex(r2Data), "url": "https://example.com/tech-ml.pack"],
            ["id": "tech-quant", "rev": "1", "bytes": r3Data.count, "sha": sha256Hex(r3Data), "url": "https://example.com/tech-quant.pack"]
        ]
    ])
    _ = try store.installDomainPack(id: "tech-ai", expectedSHA: sha256Hex(r1Data), expectedBytes: r1Data.count, data: r1Data)
    _ = try store.installDomainPack(id: "tech-ml", expectedSHA: sha256Hex(r2Data), expectedBytes: r2Data.count, data: r2Data)
    _ = try store.installDomainPack(id: "tech-quant", expectedSHA: sha256Hex(r3Data), expectedBytes: r3Data.count, data: r3Data)
    _ = try store.installDomainPack(id: "user-med", expectedSHA: sha256Hex(u1Data), expectedBytes: u1Data.count, data: u1Data)
    _ = try store.installDomainPack(id: "user-bio", expectedSHA: sha256Hex(u2Data), expectedBytes: u2Data.count, data: u2Data)

    // Register 2 user domains -> user-med & user-bio MUST come first, then 2 recommended (capped at 4)!
    let userManifest = UserDomainsManifest(
        schema: 1,
        revision: "u-rev1",
        packs: [
            UserDomainPackEntry(id: "user-med", file: "user-med.pack", bytes: u1Data.count, sha256: sha256Hex(u1Data), path: "/api/compute/ime/domains/user-med.pack"),
            UserDomainPackEntry(id: "user-bio", file: "user-bio.pack", bytes: u2Data.count, sha256: sha256Hex(u2Data), path: "/api/compute/ime/domains/user-bio.pack")
        ]
    )
    try store.saveUserDomainsManifest(userManifest)
    // Subsequent recommend push must preserve user-*.pack files!
    _ = try store.call([
        "op": "recommend", "source": srcID, "epoch": "1",
        "packs": [
            ["id": "tech-ai", "rev": "1", "bytes": r1Data.count, "sha": sha256Hex(r1Data), "url": "https://example.com/tech-ai.pack"],
            ["id": "tech-ml", "rev": "1", "bytes": r2Data.count, "sha": sha256Hex(r2Data), "url": "https://example.com/tech-ml.pack"],
            ["id": "tech-quant", "rev": "1", "bytes": r3Data.count, "sha": sha256Hex(r3Data), "url": "https://example.com/tech-quant.pack"]
        ]
    ])
    let orderedIDs = store.installedDomainURLs().map { $0.deletingPathExtension().lastPathComponent }
    check(orderedIDs == ["user-med", "user-bio", "tech-ai", "tech-ml"])

    // Full imeDictStatus check
    let fullStatus = store.dictStatusSnapshot(bundledBaseZhURL: seedZhURL, lexiconStore: lexStore, syncing: true)
    check(fullStatus["tier"] as? String == "full")
    check(fullStatus["version"] as? String == "v2-modern000001")
    check(fullStatus["wordCountEstimate"] as? Int == 3)
    check(fullStatus["lmInstalled"] as? Bool == true)
    check(fullStatus["lmVersion"] as? String == String(lmEntry.sha256.prefix(12)))
    check(fullStatus["domainCount"] as? Int == 4)
    check(fullStatus["domainNames"] as? [String] == ["user-med", "user-bio", "tech-ai", "tech-ml"])
    check(fullStatus["syncing"] as? Bool == true)
    check(fullStatus["lastSyncAt"] as? Int64 == 1_735_689_600_000)
    check(fullStatus["lastSyncSource"] as? String == "lan")
    check(fullStatus["lastError"] as? String == "")

    // Prune deleted user domain (`user-bio` removed) while preserving `user-med` & recommended packs
    let prunedManifest = UserDomainsManifest(
        schema: 1,
        revision: "u-rev2",
        packs: [
            UserDomainPackEntry(id: "user-med", file: "user-med.pack", bytes: u1Data.count, sha256: sha256Hex(u1Data), path: "/api/compute/ime/domains/user-med.pack")
        ]
    )
    try store.saveUserDomainsManifest(prunedManifest)
    check(!FileManager.default.fileExists(atPath: domainsDir.appendingPathComponent("user-bio.pack").path))
    let afterPrune = store.installedDomainURLs().map { $0.deletingPathExtension().lastPathComponent }
    check(afterPrune == ["user-med", "tech-ai", "tech-ml", "tech-quant"])

    // ExternalPackLoader refreshes both core base packs AND optional lm-zh.pack lazily
    let loader = ExternalPackLoader(storeFactory: { store })
    let worker = PinyinWorker()
    let loaderSem = DispatchSemaphore(value: 0)
    Task {
        await loader.refreshPacks(shared: true, into: worker)
        let flags = await worker.activeBaseOverrideFlags()
        check(flags.base && flags.english && flags.assoc)
        let hasLM = await worker.hasActiveLMOverride()
        check(hasLM)
        loaderSem.signal()
    }
    check(loaderSem.wait(timeout: .now() + 5.0) == .success)
}
print("optional_packs compat, LAN user domains priority/pruning & O(1) imeDictStatus tests passed")

// MARK: - 43. Private LAN ✦ AI Candidate (Debounce/Cancel/LRU/Slot #2/120ms Mis-tap/Self-Learning)

do {
    func makeCtx(
        enabled: Bool = true,
        chinese: Bool = true,
        composing: Bool = true,
        secure: Bool = false,
        voice: Bool = false,
        drawerOpen: Bool = false,
        expanded: Bool = false,
        trackpad: Bool = false,
        atEnd: Bool = true,
        raw: String = "jintianwanshangqunachifan",
        topLocal: [String] = ["今天晚上去拿吃饭", "今天晚上去哪吃饭"],
        contextBefore: String = "刚开完会，",
        generation: Int = 7,
        canTransport: Bool = true
    ) -> AIPredictController.TriggerContext {
        AIPredictController.TriggerContext(
            aiCandidateEnabled: enabled,
            effectiveChinese: chinese,
            composing: composing,
            secure: secure,
            voice: voice,
            drawerOpen: drawerOpen,
            candidateExpanded: expanded,
            isTrackpadActive: trackpad,
            isCursorAtEnd: atEnd,
            raw: raw,
            selectedPrefix: "",
            topLocal: topLocal,
            contextBefore: contextBefore,
            generation: generation,
            canTransport: canTransport
        )
    }

    // 43.1 Trigger guards
    check(AIPredictController.shouldTrigger(makeCtx()))
    check(!AIPredictController.shouldTrigger(makeCtx(enabled: false)))
    check(!AIPredictController.shouldTrigger(makeCtx(chinese: false)))
    check(!AIPredictController.shouldTrigger(makeCtx(composing: false)))
    check(!AIPredictController.shouldTrigger(makeCtx(secure: true)))
    check(!AIPredictController.shouldTrigger(makeCtx(voice: true)))
    check(!AIPredictController.shouldTrigger(makeCtx(drawerOpen: true)))
    check(!AIPredictController.shouldTrigger(makeCtx(expanded: true)))
    check(!AIPredictController.shouldTrigger(makeCtx(trackpad: true)))
    check(!AIPredictController.shouldTrigger(makeCtx(atEnd: false)))
    check(!AIPredictController.shouldTrigger(makeCtx(canTransport: false)))
    check(!AIPredictController.shouldTrigger(makeCtx(raw: "nihao")))     // < 6 letters
    check(!AIPredictController.shouldTrigger(makeCtx(raw: "zhuang")))    // single 6-letter syllable!
    check(AIPredictController.shouldTrigger(makeCtx(raw: "nihaoma")))    // 7 letters, 3 syllables

    // 43.2 Debounce cancel on rapid keystrokes + LRU cache hit/TTL/eviction/clear
    var fakeNow: TimeInterval = 100.0
    let testQueue = DispatchQueue(label: "test.ai.predict")
    let ctrl = AIPredictController(queue: testQueue, debounceSeconds: 0.04, nowProvider: { fakeNow })

    var transportCalls = 0
    var cancelledCount = 0
    var delivered = [(String, Int, String)]()

    // Rapid typing cancels first schedule before debounce fires -> only 1 transport call!
    let doneSem1 = DispatchSemaphore(value: 0)
    ctrl.schedule(
        context: makeCtx(raw: "jintianwanshang", generation: 1),
        transport: { _, _ in
            transportCalls += 1
            return { cancelledCount += 1 }
        },
        onSuggestion: { text, gen, raw in delivered.append((text, gen, raw)) }
    )
    ctrl.schedule(
        context: makeCtx(raw: "jintianwanshangqunachifan", generation: 2),
        transport: { _, done in
            transportCalls += 1
            done("今天晚上去哪儿吃饭")
            return { cancelledCount += 1 }
        },
        onSuggestion: { text, gen, raw in
            delivered.append((text, gen, raw))
            doneSem1.signal()
        }
    )
    check(doneSem1.wait(timeout: .now() + 1.0) == .success)
    check(transportCalls == 1)
    check(delivered.count == 1 && delivered[0] == ("今天晚上去哪儿吃饭", 2, "jintianwanshangqunachifan"))
    check(ctrl.cacheCount == 1)

    // Immediate LRU cache hit (no second transport call!)
    var cacheHitText = ""
    ctrl.schedule(
        context: makeCtx(raw: "jintianwanshangqunachifan", generation: 3),
        transport: { _, _ in
            transportCalls += 1
            return nil
        },
        onSuggestion: { text, _, _ in cacheHitText = text }
    )
    check(transportCalls == 1 && cacheHitText == "今天晚上去哪儿吃饭")

    // In-flight cancel when keystroke arrives before transport replies
    let inFlightStarted = DispatchSemaphore(value: 0)
    var lateDone: ((String?) -> Void)?
    fakeNow += 35.0 // Expire 30s TTL
    ctrl.schedule(
        context: makeCtx(raw: "jintianwanshangqunachifan", generation: 4),
        transport: { _, done in
            transportCalls += 1
            lateDone = done
            inFlightStarted.signal()
            return { cancelledCount += 1 }
        },
        onSuggestion: { text, gen, raw in delivered.append((text, gen, raw)) }
    )
    check(inFlightStarted.wait(timeout: .now() + 1.0) == .success)
    testQueue.sync { ctrl.cancel() }
    check(cancelledCount == 1)
    lateDone?("过期候选")
    testQueue.sync {}
    check(delivered.count == 1) // Stale late response dropped!

    // Background / secure clears LRU cache
    let doneSem2 = DispatchSemaphore(value: 0)
    ctrl.schedule(
        context: makeCtx(raw: "mingtiankaishigongzuo", generation: 5),
        transport: { _, done in
            done("明天开始工作")
            return nil
        },
        onSuggestion: { _, _, _ in doneSem2.signal() }
    )
    check(doneSem2.wait(timeout: .now() + 1.0) == .success)
    check(ctrl.cacheCount >= 1)
    ctrl.handleBackgroundOrSecure()
    check(ctrl.cacheCount == 0)

    // 43.3 Slot #2 injection invariance, dedup, 120ms mis-tap guard & self-learning commit
    let baseCands = [
        PinyinCandidate(text: "今天晚上去拿吃饭", consumed: 25, last: "吃饭", generation: 7),
        PinyinCandidate(text: "今天晚上去哪吃饭", consumed: 25, last: "吃饭", generation: 7),
        PinyinCandidate(text: "今天晚上去哪儿吃饭", consumed: 25, last: "吃饭", generation: 7)
    ]
    // Identical to Slot #1 -> nil (never rewrite Slot #1)
    check(AIPredictController.injectAICandidate("今天晚上去拿吃饭", raw: "jintianwanshangqunachifan", generation: 7, into: baseCands) == nil)
    // Exists at index 2 -> deduped & promoted to Slot #2 (index 1) with isAI == true, Slot #1 untouched!
    let injected = AIPredictController.injectAICandidate("今天晚上去哪儿吃饭", raw: "jintianwanshangqunachifan", generation: 7, into: baseCands)!
    check(injected.count == 3)
    check(injected[0].text == "今天晚上去拿吃饭" && !injected[0].isAI)
    check(injected[1].text == "今天晚上去哪儿吃饭" && injected[1].isAI && injected[1].consumed == 25)
    check(injected[2].text == "今天晚上去哪吃饭" && !injected[2].isAI)

    // 120ms mis-tap guard boundaries
    check(AIPredictController.isWithinMistapGuard(insertedAt: 10.0, now: 10.0))
    check(AIPredictController.isWithinMistapGuard(insertedAt: 10.0, now: 10.119))
    check(!AIPredictController.isWithinMistapGuard(insertedAt: 10.0, now: 10.121))
    check(!AIPredictController.isWithinMistapGuard(insertedAt: 0.0, now: 0.12))
    check(!AIPredictController.isWithinMistapGuard(insertedAt: nil, now: 10.05))

    // End-to-end PinyinSession injection -> pickCandidate(1) -> UserLexiconStore self-learning
    var aiSession = PinyinSession()
    for ch in "jintianwanshangqunachifan" { _ = aiSession.send(.type(String(ch))) }
    let gen = aiSession.generation
    aiSession.receive([
        PinyinCandidate(text: "今天晚上去拿吃饭", consumed: 25, last: "吃饭", generation: gen),
        PinyinCandidate(text: "今天晚上去哪吃饭", consumed: 25, last: "吃饭", generation: gen)
    ], generation: gen)
    check(aiSession.injectAICandidate("今天晚上去哪儿吃饭", generation: gen, raw: aiSession.raw))
    check(aiSession.candidates[0].text == "今天晚上去拿吃饭" && !aiSession.candidates[0].isAI)
    check(aiSession.candidates[1].text == "今天晚上去哪儿吃饭" && aiSession.candidates[1].isAI)
    // Stale generation or mismatched raw rejected
    check(!aiSession.injectAICandidate("别的句子", generation: gen + 1, raw: aiSession.raw))
    check(!aiSession.injectAICandidate("别的句子", generation: gen, raw: "wrongraw"))
    let commitActions = aiSession.send(.pickCandidate(1))
    check(commitActions == [.insert("今天晚上去哪儿吃饭")])
    check(aiSession.lastCommit?.text == "今天晚上去哪儿吃饭")
    check(aiSession.lastCommit?.keys == "jintianwanshangqunachifan")

    let learnDir = FileManager.default.temporaryDirectory.appendingPathComponent("ai-learn-\(UUID().uuidString)", isDirectory: true)
    defer { try? FileManager.default.removeItem(at: learnDir) }
    let learnStore = UserLexiconStore(root: learnDir)
    if let committed = aiSession.lastCommit {
        learnStore.recordCommit(text: committed.text, pinyin: committed.keys, prevContext: nil, secure: false)
    }
    check(learnStore.learnedWords(forPinyin: "jintianwanshangqunachifan", limit: 4).contains("今天晚上去哪儿吃饭"))

    // 43.4 Build registration & architecture redline guards
    let iosRoot = URL(fileURLWithPath: FileManager.default.currentDirectoryPath)
    let pluginJSON = try String(contentsOf: iosRoot.appendingPathComponent("../mygo-plugin.json"), encoding: .utf8)
    check(pluginJSON.contains("ios/MypelessKeyboard/AIPredictController.swift"))
    let buildScript = try String(contentsOf: iosRoot.appendingPathComponent("../../../cmd/mobile/build-ios-keyboard.sh"), encoding: .utf8)
    check(buildScript.contains("\"$src/LanguageModelPack.swift\""))
    let kvcSrc = try String(contentsOf: iosRoot.appendingPathComponent("MypelessKeyboard/KeyboardViewController.swift"), encoding: .utf8)
    check(!kvcSrc.contains("syncBasePacks("))
    check(kvcSrc.contains("IMEPackStore.basePacksUpdatedNotification"))
    let remoteSrc = try String(contentsOf: iosRoot.appendingPathComponent("RemoteInput.swift"), encoding: .utf8)
    check(remoteSrc.contains("case \"imeDictStatus\":"))
    check(remoteSrc.contains("case \"imeDictSyncNow\":"))
    check(remoteSrc.contains("case \"imeSyncUserDomains\":"))
    check(remoteSrc.contains("aiCandidateEnabled"))
}
print("Private LAN ✦ AI candidate (debounce/cancel/LRU/Slot #2/120ms mis-tap/self-learning) tests passed")

// Scan the same geometry that assigns actual grid frames, including fractional cap edges.
private func scanGrid(_ page: KeyPage, size: CGSize, secure: Bool, composing: Bool, globe: Bool) -> Int {
    let keys = page.strokes(chinese: !secure, composing: composing, secure: secure, globe: globe)
    let grid = page.geometry(keys, size: size, globe: globe, secure: secure)
    let mask = secure ? 0 : PinyinHitBiasSpec.continuationMask(for: composing ? "sh" : "")
    let bottom = grid[3]
    if !page.isNumpad {
        check(keys[3].contains(.language) == !secure)
        let space = bottom.first { $0.key == .space }!
        let fraction: CGFloat = globe ? 0.355 : 0.42
        check(abs(space.frame.width / size.width - fraction - (secure ? 0.11 : 0)) < 1e-8)
    }
    var edge: CGFloat = 0
    for region in bottom {
        check(region.frame.minX == edge && region.frame.width > 0)
        edge = region.frame.maxX
    }
    check(abs(edge - size.width) < 1e-8)
    var count = 0
    for y in 0..<Int(size.height) {
        let r = Int(CGFloat(y) * 4 / size.height)
        let row = grid[r]
        var xs: [CGFloat] = [0.5, size.width - 0.5]
        for (i, key) in row.enumerated() {
            xs += [key.face.minX, key.face.maxX, key.face.midX]
            if i > 0 { xs.append((row[i - 1].face.maxX + key.face.minX) / 2) }
        }
        for index in 0..<(Int(size.width) + xs.count) {
            let x = index < xs.count ? xs[index] : CGFloat(index - xs.count)
            let point = CGPoint(x: x, y: CGFloat(y))
            guard let hit = page.hit(point, in: grid, mask: mask) else { fatalError("Hole at \(point)") }
            count += 1
            let key = grid[hit.row][hit.col].key
            if let col = row.firstIndex(where: { $0.face.contains(point) }) {
                check(hit.row == r && hit.col == col)
            } else if page != .letters || r == 3 {
                check(hit.row == r && row[hit.col].frame.contains(point))
            } else if r == 1 && x < row[0].face.minX {
                check(key == .type("a"))
            } else if r == 1 && x >= row.last!.face.maxX {
                check(key == .type("l"))
            } else if r == 2 && x < row[0].face.minX {
                check(key == (composing ? .type("'") : .shift))
            } else if r == 2 && x >= row.last!.face.maxX {
                check(key == .delete)
            } else if r == 2 && x >= row[0].face.maxX && x < row[1].face.minX {
                let mid = (row[0].face.maxX + row[1].face.minX) / 2
                check(key == .type(composing && x < mid ? "'" : "z"))
            } else if r == 2 && x >= row[row.count - 2].face.maxX && x < row.last!.face.minX {
                check(key == .type("m"))
            } else {
                guard case .type = key, hit.row < 3 else { fatalError("Modifier stole \(point)") }
            }
        }
    }
    return count
}

do {
    var count = 0
    for width: CGFloat in [320, 375, 390, 430, 844] {
        for mode: OneHandedMode in [.off, .left, .right] {
            let size = KeyboardLayoutSpec.oneHandedFrames(containerWidth: width,
                containerHeight: width > 500 ? 172 : 236, mode: mode, isCompactHeight: width > 500).grid.size
            for secure in [false, true] {
                for globe in [false, true] {
                    for page: KeyPage in [.letters, .numbers, .symbols, .numpad(.letters), .numpad(.decimal), .numpad(.phoneSymbols)] {
                        count += scanGrid(page, size: size, secure: secure, composing: false, globe: globe)
                    }
                    if !secure { count += scanGrid(.letters, size: size, secure: false, composing: true, globe: globe) }
                }
            }
        }
    }
    print("Grid coverage passed: \(count) points, 0 holes or ownership errors")
}

private struct PressReplay {
    var tracks = [KeyPressState]()
    var output = ""
    var shift = KeyboardShift.off
    var page = KeyPage.letters
    var deleting = false

    mutating func down(_ key: KeyStroke) {
        let seq = UInt64(tracks.count)
        var chord = false
        for i in tracks.indices where !tracks[i].committed {
            if tracks[i].holdShift(for: key, on: page) { chord = true }
        }
        let snapshot = KeyDownSnapshot(layoutVersion: seq, page: page, frozenKey: key,
            uppercase: chord || shift != .off, chinese: false, mask: 0, gap: false)
        if snapshot.stopsDelete { deleting = false }
        if key == .delete { deleting = true }
        for i in tracks.indices where tracks[i].rollsOver(before: seq) { up(i) }
        tracks.append(KeyPressState(seq: seq, snapshot: snapshot))
    }

    mutating func up(_ i: Int) {
        guard !tracks[i].committed else { return }
        let key = tracks[i].settle()
        if tracks[i].snapshot.frozenKey == .shift {
            shift = shift.released(chord: tracks[i].usedAsChord, doubleTap: false)
        } else if case .type(let text) = key {
            output += text
            if shift == .once { shift = .off }
        } else if key == .space {
            output += " "
            page = .letters
        }
    }
}

do {
    let n = KeyDownOrder(time: 1, shift: false, point: CGPoint(x: 200, y: 120))
    let i = KeyDownOrder(time: 2, shift: false, point: CGPoint(x: 250, y: 10))
    let shift = KeyDownOrder(time: 2, shift: true, point: CGPoint(x: 10, y: 120))
    let u = KeyDownOrder(time: 2, shift: false, point: CGPoint(x: 200, y: 10))
    var batch = [i, u, shift, n]
    orderTouches(&batch, by: <)
    check(batch == [n, shift, u, i])
    for word in ["ni", "nihao", "aa"] {
        var replay = PressReplay()
        for letter in word { replay.down(.type(String(letter))) }
        for index in replay.tracks.indices.reversed() { replay.up(index) }
        check(replay.output == word)
        var ended = Array(replay.tracks.reversed())
        orderTouches(&ended) { $0.downSeq < $1.downSeq }
        check(ended.map(\.downSeq) == Array(0..<UInt64(word.count)))
        check(ended[0].settle() == nil)
    }
    var chord = PressReplay()
    chord.down(.shift)
    chord.down(.type("a"))
    chord.down(.type("b"))
    chord.up(0)
    chord.down(.type("c"))
    chord.up(3)
    chord.up(2)
    chord.up(1)
    check(chord.output == "ABc")
    var tap = PressReplay()
    tap.down(.shift)
    tap.up(0)
    tap.down(.type("a"))
    tap.up(1)
    check(tap.output == "A" && tap.shift == .off)
    check(KeyboardShift.once.released(chord: false, doubleTap: true) == .locked)
    check(KeyboardShift.locked.released(chord: true, doubleTap: false) == .locked)
    var symbols = PressReplay()
    symbols.page = .symbols
    symbols.down(.space)
    symbols.down(.type("#"))
    check(symbols.page == .letters && symbols.tracks[1].snapshot.page == .symbols)
    symbols.up(1)
    check(symbols.output == " #")
    var presses = KeyPressCount()
    presses.change(true)
    presses.change(true)
    presses.change(false)
    check(presses.count == 1)
    presses.change(false)
    check(presses.count == 0)
    for key: KeyStroke in [.type("a"), .space] {
        var repeatDelete = PressReplay()
        repeatDelete.down(.delete)
        check(repeatDelete.deleting)
        repeatDelete.down(key)
        check(!repeatDelete.deleting)
    }
    let bounds = CGRect(x: 0, y: 0, width: 390, height: 236)
    for point in [CGPoint(x: 170, y: 125), CGPoint(x: -24, y: -28), CGPoint(x: 414, y: 256)] {
        check(!TypingMistouchSpec.shouldCancelCharacterByDragOut(startPoint: CGPoint(x: 100, y: 100),
            currentPoint: point, keyWidth: 39, gridBounds: bounds))
    }
    let mask = PinyinHitBiasSpec.continuationMask(for: "n")
    for gap in [true, false] {
        let down = KeyDownSnapshot(layoutVersion: 1, page: .letters, frozenKey: .type("j"),
            uppercase: false, chinese: true, mask: 0, gap: gap)
        check(down.shouldRecalibrate(page: .letters, mask: mask) == gap)
        check(!down.shouldRecalibrate(page: .symbols, mask: mask))
        check(!down.shouldRecalibrate(page: .letters, mask: 0))
        var press = KeyPressState(seq: 1, snapshot: down)
        if down.shouldRecalibrate(page: .letters, mask: mask) { press.replacement = .type("i") }
        check(press.settle() == .type(gap ? "i" : "j"))
        check(press.frozenStroke == .type("j"))
    }
    print("Ordered rollover, chord Shift, frozen page, press counts and delete interruption passed")
}
