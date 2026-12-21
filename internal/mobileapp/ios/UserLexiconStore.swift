import Foundation
import Darwin

final class UserLexiconStore {
    struct SyncEntry: Codable, Equatable {
        let text: String
        let pinyin: String?
        let count: Int
        let lastUsedAt: Int64
    }

    private struct Record: Codable {
        var count = 0
        var lastUsedAt: Int64 = 0
        var pinyin: String?
        var syncedCount = 0

        mutating func touch(_ now: Int64) {
            count = min(count + 1, 1_000_000)
            lastUsedAt = now
        }

        func bonus(_ now: Int64) -> Int {
            let days = Double(max(0, now - lastUsedAt)) / 86400
            return min(48, Int((8 * log2(Double(count) + 1) + 16 / (1 + days)) / (1 + days / 30)))
        }
    }

    private struct State: Codable {
        var words: [String: Record] = [:]
        var bigrams: [String: [String: Record]] = [:]
    }

    private let file: URL
    private let lock = NSLock()
    private var state = State()
    private var index: [String: Set<String>] = [:]
    private var inode: UInt64?
    private var pairs = 0

    init(root: URL? = nil) {
        let files = FileManager.default
        var directory = root
        #if os(iOS)
        if directory == nil, let group = Bundle.main.object(forInfoDictionaryKey: "IMEAppGroup") as? String,
           let container = files.containerURL(forSecurityApplicationGroupIdentifier: group) {
            directory = container.appendingPathComponent("Library/Application Support/UserLexicon")
        }
        #endif
        var folder = directory ?? files.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("UserLexicon")
        try? files.createDirectory(at: folder, withIntermediateDirectories: true)
        if root == nil {
            var flags = URLResourceValues()
            flags.isExcludedFromBackup = true
            try? folder.setResourceValues(flags)
        }
        file = folder.appendingPathComponent("learning.json")
        try? reload()
    }

    private var fileID: UInt64? {
        (try? FileManager.default.attributesOfItem(atPath: file.path)[.systemFileNumber]) as? UInt64
    }

    private func reload() throws {
        let id = fileID
        guard id != inode else { return }
        state = try id == nil ? State() : JSONDecoder().decode(State.self, from: Data(contentsOf: file))
        inode = id
        pairs = state.bigrams.values.reduce(0) { $0 + $1.count }
        index.removeAll()
        for (text, word) in state.words {
            if let key = word.pinyin { index[key, default: []].insert(text) }
        }
    }

    // The extension and host have separate caches. Lock a stable sibling file
    // across reload, edit and atomic replacement, including acknowledgement writes.
    private func update(_ edit: () -> Void) {
        lock.lock()
        defer { lock.unlock() }
        let fd = open(file.appendingPathExtension("lock").path, O_CREAT | O_RDWR, 0o600)
        guard fd >= 0 else { return }
        defer { close(fd) }
        guard flock(fd, LOCK_EX) == 0 else { return }
        do {
            try reload()
            edit()
            try JSONEncoder().encode(state).write(to: file, options: .atomic)
            inode = fileID
        } catch {
            inode = nil
        }
    }

    private static func valid(_ text: String) -> Bool {
        let chars = text.unicodeScalars
        return (1...24).contains(chars.count) && chars.contains(where: CharacterSet.letters.contains)
            && !chars.contains(where: CharacterSet.controlCharacters.contains)
    }

    private static func syncable(_ text: String) -> Bool {
        let chars = text.unicodeScalars
        guard (2...12).contains(chars.count) else { return false }
        var han = false
        for c in chars {
            if c.properties.isUnifiedIdeograph { han = true }
            else if !c.isASCII || !CharacterSet.alphanumerics.contains(c) { return false }
        }
        return han
    }

    private static func key(_ pinyin: String?) -> String? {
        guard let pinyin else { return nil }
        let key = pinyin.lowercased().filter { $0 != "'" && $0 != " " }
        guard (1...72).contains(key.utf8.count), key.utf8.allSatisfy({ (97...122).contains($0) }) else { return nil }
        return key
    }

    private static func colder(_ a: Record, _ b: Record) -> Bool {
        (a.count, a.lastUsedAt) < (b.count, b.lastUsedAt)
    }

    private func unindex(_ text: String, _ key: String?) {
        guard let key else { return }
        index[key]?.remove(text)
        if index[key]?.isEmpty == true { index[key] = nil }
    }

    func recordCommit(text: String, pinyin: String?, prevContext: String?, secure: Bool) {
        guard !secure, Self.valid(text) else { return }
        update {
            let now = Int64(Date().timeIntervalSince1970)
            var word = state.words[text] ?? Record()
            word.touch(now)
            if let key = Self.key(pinyin), key != word.pinyin {
                unindex(text, word.pinyin)
                word.pinyin = key
                index[key, default: []].insert(text)
            }
            state.words[text] = word
            if state.words.count > 3000, let cold = state.words.min(by: { Self.colder($0.value, $1.value) }) {
                unindex(cold.key, cold.value.pinyin)
                state.words[cold.key] = nil
            }
            guard let context = prevContext else { return }
            let prev = String(context.suffix(4))
            guard Self.valid(prev) else { return }
            var row = state.bigrams[prev] ?? [:]
            if row[text] == nil { pairs += 1 }
            row[text, default: Record()].touch(now)
            if row.count > 8, let cold = row.min(by: { Self.colder($0.value, $1.value) }) {
                row[cold.key] = nil
                pairs -= 1
            }
            state.bigrams[prev] = row
            if pairs > 4000 { evictPair() }
        }
    }

    private func evictPair() {
        var cold: (String, String, Record)?
        for (prev, row) in state.bigrams {
            for (next, record) in row {
                if let current = cold, !Self.colder(record, current.2) { continue }
                cold = (prev, next, record)
            }
        }
        if let (prev, next, _) = cold {
            state.bigrams[prev]?[next] = nil
            if state.bigrams[prev]?.isEmpty == true { state.bigrams[prev] = nil }
            pairs -= 1
        }
    }

    func boostCandidates(pinyin: String, base: [(text: String, score: Int)]) -> [(text: String, score: Int)] {
        lock.lock()
        defer { lock.unlock() }
        guard let key = Self.key(pinyin), let matches = index[key] else { return base }
        let now = Int64(Date().timeIntervalSince1970)
        return base.map { text, score in
            let bonus = matches.contains(text) ? state.words[text]?.bonus(now) ?? 0 : 0
            return (text, min(score, Int.max - bonus) + bonus)
        }
    }

    func learnedWords(forPinyin pinyin: String, limit: Int) -> [String] {
        lock.lock()
        defer { lock.unlock() }
        guard limit > 0, let key = Self.key(pinyin), let matches = index[key] else { return [] }
        let now = Int64(Date().timeIntervalSince1970)
        return Array(matches.sorted { (state.words[$0]?.bonus(now) ?? 0) > (state.words[$1]?.bonus(now) ?? 0) }.prefix(limit))
    }

    func associations(after prevContext: String, limit: Int) -> [String] {
        lock.lock()
        defer { lock.unlock() }
        guard limit > 0 else { return [] }
        var result: [String] = []
        for size in (1...4).reversed() {
            guard let row = state.bigrams[String(prevContext.suffix(size))] else { continue }
            for item in row.sorted(by: { Self.colder($1.value, $0.value) }) where !result.contains(item.key) {
                result.append(item.key)
                if result.count == limit { return result }
            }
        }
        return result
    }

    func pendingSyncEntries(limit: Int) -> [SyncEntry] {
        lock.lock()
        defer { lock.unlock() }
        guard limit > 0 else { return [] }
        do { try reload() } catch { return [] }
        let pending = state.words.filter { text, word in
            word.count >= 2 && word.count > word.syncedCount && Self.syncable(text)
        }
        return pending.sorted { Self.colder($1.value, $0.value) }.prefix(limit).map { text, word in
            SyncEntry(text: text, pinyin: word.pinyin, count: word.count, lastUsedAt: word.lastUsedAt)
        }
    }

    func markSynced(_ entries: [SyncEntry]) {
        update {
            for entry in entries {
                guard let word = state.words[entry.text], entry.count <= word.count,
                      entry.count > word.syncedCount, entry.lastUsedAt <= word.lastUsedAt else { continue }
                state.words[entry.text]?.syncedCount = entry.count
            }
        }
    }
}
