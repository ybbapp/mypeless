// From internal/mobileapp/ios on macOS:
// swiftc MPYFile.swift IMEPackStore.swift MypelessKeyboard/Pinyin*.swift MypelessKeyboardTests/main.swift -o /tmp/mpy-tests && /tmp/mpy-tests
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
    let words = Array(Set(rows.map { $0.text })).sorted()
    let hasEdge = words.contains("北京") && words.contains("大学") && !personal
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
        data.put(rows.first { $0.text == text }!.freq, at + 8)
        data.put(count, at + 12)
        if hasEdge && text == "北京" {
            count = 1
            data.put(1, at + 16, 2)
            data.put(words.firstIndex(of: "大学")!, edge)
            data.put(1024, edge + 4, 2)
        }
        data.put(personal ? 768 : 0, at + 18, 2)
        data.append(contentsOf: text.utf8)
    }
    for (i, item) in rows.enumerated() {
        let at = reading + i * 16
        data.put(words.firstIndex(of: item.text)!, at)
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

let rows: [Row] = [("你","ni","n",100), ("好","hao","h",100), ("你好","nihao","nh",200),
    ("北","bei","b",30), ("京","jing","j",20), ("北京","beijing","bj",100), ("大学","daxue","dx",100),
    ("北京大学","beijingdaxue","bjdx",1000), ("Go语言","goyuyan","gyy",100),
    ("重庆","chongqing","cq",50), ("重","zhong","z",20), ("重","chong","c",20)]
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
for offset in [8, 24, 96, 102, 116, 96 + 24 * 11, 96 + 24 * 11 + 16 * 12 + 4] {
    var bad = data
    bad.put(0xffffffff, offset)
    bad.seal()
    check((try? MPYFile(data: bad, personal: false)) == nil)
}
var reversed = data
let firstIndex = 96 + 24 * 11 + 16 * 12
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
print("MPY1, decoder and session tests passed")

// Optional cross-platform fixtures: pass the M1 commit or merged HEAD as argv[1].
if CommandLine.arguments.count >= 2 {
    func fixture(_ name: String) throws -> Data {
        let task = Process(), output = Pipe()
        task.executableURL = URL(fileURLWithPath: "/usr/bin/git")
        task.arguments = ["show", CommandLine.arguments[1] + ":testdata/ime/" + name]
        task.standardOutput = output
        try task.run()
        let data = output.fileHandleForReading.readDataToEndOfFile()
        task.waitUntilExit()
        check(task.terminationStatus == 0)
        return data
    }
    let bytes = try fixture("base-sample.pack")
    let go = try PinyinDecoder(base: MPYFile(data: bytes, personal: false),
                               personal: MPYFile(data: fixture("personal-sample.pack")))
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
    for (field, offset) in spec["corruptXor255ThenRehashExceptSha"] as! [String: Int] {
        var bad = bytes
        bad[offset] ^= 255
        if field != "sha" { bad.seal() }
        check((try? MPYFile(data: bad, personal: false)) == nil)
    }
    let ops = spec["applyIMEPack"] as! [[String: Any]]
    let store = IMEPackStore(root: nil, keychain: MemoryEnvelope())
    _ = try store.call(ops[0])
    _ = try store.call(ops[1])
    try check(NSDictionary(dictionary: store.call(nil)).isEqual(to: spec["imePackState"] as! [String: Any]))
    _ = try store.call(ops[2])
    check((try? store.call(ops[1])) == nil)
    print("M1 binary and JSON vectors passed")
}

if CommandLine.arguments.count > 2 {
    let file = URL(fileURLWithPath: CommandLine.arguments[2])
    let production = try PinyinDecoder(base: MPYFile(url: file, personal: false), personal: nil)
    for (key, expected) in [("nihao", "你好"), ("beijing", "北京"), ("bei'jing", "北京"),
                            ("bjdx", "北京大学"), ("beijingdaxue", "北京大学"), ("jintiantianqi", "今天天气")] {
        let first = try production.decode(key).first
        print(key, first?.text ?? "")
        check(first?.text == expected && first?.consumed == key.utf8.count)
    }
}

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
defer { try? FileManager.default.removeItem(at: scratch) }
for root in [nil, scratch] {
    let envelope = MemoryEnvelope()
    let store = IMEPackStore(root: root, keychain: envelope)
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
    _ = try store.call(first)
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
}
print("File and simulated Keychain install, rollback, limit and removal passed")
