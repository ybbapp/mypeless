import Foundation
import UniformTypeIdentifiers

@main enum ShareInboxTests {
    static func check(_ condition: @autoclosure () throws -> Bool, line: Int = #line) throws {
        if try !condition() { fatalError("failed at line " + String(line)) }
    }

    static func rejects(_ failure: ShareInbox.Failure, _ action: () throws -> Void) throws {
        do { try action(); fatalError("expected " + failure.rawValue) }
        catch let error as ShareInbox.Failure { try check(error == failure) }
    }

    static func main() throws {
        let fm = FileManager.default
        let base = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        defer { try? fm.removeItem(at: base) }
        let inbox = ShareInbox(container: base)
        let root = base.appendingPathComponent("SharedIncoming")
        func batches() throws -> [[String: Any]] { try inbox.consume()["batches"] as! [[String: Any]] }
        func publish(_ value: String) throws -> String { try ShareInbox.Writer(inbox).commit(text: value) }
        try check(ShareInbox(container: nil).consume()["root"] as? String == "")
        try rejects(.no_group) { _ = try ShareInbox.Writer(ShareInbox(container: nil)) }
        try rejects(.invalid) { try inbox.finish("../", outcome: "sent") }
        try rejects(.invalid) { try inbox.finish(UUID().uuidString.lowercased(), outcome: "delete") }
        let name = ShareInbox.safeName("../../" + String(repeating: "中", count: 120) + ".png", index: 1, suffix: "png")
        try check(name.utf8.count <= 180 && name.hasSuffix(".png") && !name.contains("/"))
        try check(ShareInbox.safeName("..", index: 1, suffix: "bin") == "attachment-01.bin")
        try rejects(.invalid) { try ShareInbox.checkText(String(UnicodeScalar(0))) }
        try rejects(.empty) { try ShareInbox.checkText("  ") }
        let maxText = String(repeating: "😀", count: 16384)
        try rejects(.too_large) { try ShareInbox.checkText(maxText + "x") }
        let first = try publish(maxText)
        try check(ShareInbox.valid(first) && !ShareInbox.valid(first.uppercased()))
        try check(batches().first?["text"] as? String == maxText)
        try inbox.mark(first)
        try inbox.mark(first)
        try check(ShareInbox(container: base).consume()["attemptedIds"] as? [String] == [first])
        let second = try publish("b")
        let third = try publish("c")
        try rejects(.too_many) { _ = try publish("d") }
        try check(batches().count == 3)
        for id in [first, second, third, third] { try inbox.finish(id, outcome: "sent") }
        let source = base.appendingPathComponent("a.txt")
        func resize(_ bytes: Int) throws {
            try Data().write(to: source, options: .atomic)
            let handle = try FileHandle(forWritingTo: source)
            try handle.truncate(atOffset: UInt64(bytes))
            try handle.close()
        }
        func append(_ writer: ShareInbox.Writer, _ url: URL) throws {
            try writer.append(url, name: "../photo.jpg", type: .jpeg, cancelled: { false })
        }
        for size in [0, ShareInbox.fileLimit + 1] {
            try resize(size)
            let writer = try ShareInbox.Writer(inbox)
            try rejects(size == 0 ? .empty : .too_large) { try append(writer, source) }
            writer.discard()
        }
        try resize(1)
        let link = base.appendingPathComponent("link")
        try fm.createSymbolicLink(at: link, withDestinationURL: source)
        let writer = try ShareInbox.Writer(inbox)
        try rejects(.invalid) { try append(writer, link) }
        try fm.removeItem(at: link)
        try fm.linkItem(at: source, to: link)
        try rejects(.invalid) { try append(writer, source) }
        try fm.removeItem(at: link)
        for _ in 1...9 { try append(writer, source) }
        try rejects(.too_many) { try append(writer, source) }
        try rejects(.mixed_content) { _ = try writer.commit(text: "body") }
        try check(batches().isEmpty)
        let id = try writer.commit(text: nil)
        let files = try batches()[0]["files"] as! [[String: Any]]
        try check(files.count == 9 && files[8]["path"] as? String == "09.bin")
        try check(files[0]["name"] as? String == "photo.bin" && files[0]["isImage"] as? Bool == false)
        try Data().write(to: root.appendingPathComponent(id + "/01.bin"))
        try check(batches().isEmpty)
        let large = try ShareInbox.Writer(inbox)
        try resize(ShareInbox.fileLimit)
        for _ in 1...4 { try append(large, source) }
        let full = try ShareInbox.Writer(inbox)
        for _ in 1...4 { try append(full, source) }
        let fullID = try full.commit(text: nil)
        let overflow = try ShareInbox.Writer(inbox)
        try rejects(.no_space) { _ = try overflow.commit(text: "x") }
        overflow.discard()
        try resize(1)
        try rejects(.too_large) { try append(large, source) }
        large.discard()
        try inbox.finish(fullID, outcome: "cancelled")
        let cancelled = try ShareInbox.Writer(inbox)
        do {
            try cancelled.append(source, name: nil, type: .data, cancelled: { true })
            fatalError("expected cancellation")
        } catch is CancellationError {}
        cancelled.discard()
        let broken = try publish("broken")
        try Data("{".utf8).write(to: root.appendingPathComponent(broken + "/manifest.json"))
        try check(batches().isEmpty)
        let stale = root.appendingPathComponent(".partial-" + UUID().uuidString.lowercased())
        try fm.createDirectory(at: stale, withIntermediateDirectories: false)
        try fm.setAttributes([.modificationDate: Date(timeIntervalSinceNow: -7200)], ofItemAtPath: stale.path)
        let old = try publish("old")
        let manifest = root.appendingPathComponent(old + "/manifest.json")
        var object = try JSONSerialization.jsonObject(with: Data(contentsOf: manifest)) as! [String: Any]
        object["createdAtMs"] = 1
        try JSONSerialization.data(withJSONObject: object).write(to: manifest)
        try check(batches().isEmpty)
        try check(fm.contentsOfDirectory(atPath: root.path).isEmpty)
        print("ShareInboxTests passed, 0 failures")
    }
}
