import Foundation
import Darwin

final class UserLexiconStore {
    static let maxWords = 10_000
    static let maxBigrams = 20_000
    static let maxBigramRow = 12
    static let flushDebounceSeconds: TimeInterval = 0.80

    struct SyncEntry: Codable, Equatable {
        let text: String
        let pinyin: String?
        let count: Int
        let lastUsedAt: Int64
    }

    struct LearnedMatch: Equatable {
        enum Kind: Equatable { case exact, short, prefix }
        let text: String
        let kind: Kind
    }

    private struct Record: Codable {
        var count = 0
        var lastUsedAt: Int64 = 0
        var pinyin: String?
        var short: String?
        var syncedCount = 0

        mutating func touch(_ now: Int64, delta: Int = 1) {
            count = min(count + max(1, delta), 1_000_000)
            lastUsedAt = max(lastUsedAt, now)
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

    private final class Snapshot {
        let words: [String: Record]
        let bigrams: [String: [String: Record]]
        let index: [String: Set<String>]
        let shortIndex: [String: Set<String>]
        let sortedKeys: [String]

        init(
            words: [String: Record] = [:],
            bigrams: [String: [String: Record]] = [:],
            index: [String: Set<String>] = [:],
            shortIndex: [String: Set<String>] = [:],
            sortedKeys: [String] = []
        ) {
            self.words = words
            self.bigrams = bigrams
            self.index = index
            self.shortIndex = shortIndex
            self.sortedKeys = sortedKeys
        }
    }

    private enum PendingMutation {
        case word(text: String, pinyin: String?, short: String?, countDelta: Int, lastUsedAt: Int64)
        case bigram(prev: String, text: String, countDelta: Int, lastUsedAt: Int64)
        case synced(text: String, count: Int, lastUsedAt: Int64)
    }

    private let file: URL
    private let snapshotLock = NSLock()
    private var snapshot = Snapshot()

    private let stateLock = NSLock()
    private var state = State()
    private var index: [String: Set<String>] = [:]
    private var shortIndex: [String: Set<String>] = [:]
    private var sortedKeys: [String] = []
    private var sortedKeysDirty = false
    private var pairs = 0
    private var inode: UInt64?
    private var dirty = false
    private var pendingMutations: [PendingMutation] = []
    private var flushWorkItem: DispatchWorkItem?
    private let persistQueue = DispatchQueue(label: "mypeless.userlexicon.persist", qos: .utility)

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
        stateLock.lock()
        try? reloadLocked()
        rebuildSnapshotLocked()
        stateLock.unlock()
    }

    deinit {
        stateLock.lock()
        flushWorkItem?.cancel()
        flushWorkItem = nil
        let needsFlush = dirty || !pendingMutations.isEmpty
        stateLock.unlock()
        if needsFlush {
            performFlush()
        }
    }

    private func currentSnapshot() -> Snapshot {
        snapshotLock.lock()
        let current = snapshot
        snapshotLock.unlock()
        return current
    }

    private func rebuildSnapshotLocked() {
        if sortedKeysDirty {
            sortedKeys = index.keys.sorted()
            sortedKeysDirty = false
        }
        let next = Snapshot(
            words: state.words,
            bigrams: state.bigrams,
            index: index,
            shortIndex: shortIndex,
            sortedKeys: sortedKeys
        )
        snapshotLock.lock()
        snapshot = next
        snapshotLock.unlock()
    }

    private var fileID: UInt64? {
        (try? FileManager.default.attributesOfItem(atPath: file.path)[.systemFileNumber]) as? UInt64
    }

    private func reloadLocked() throws {
        let id = fileID
        guard id != inode else { return }
        state = try id == nil ? State() : JSONDecoder().decode(State.self, from: Data(contentsOf: file))
        inode = id
        rebuildIndicesLocked()
    }

    private func rebuildIndicesLocked() {
        pairs = state.bigrams.values.reduce(0) { $0 + $1.count }
        index.removeAll(keepingCapacity: true)
        shortIndex.removeAll(keepingCapacity: true)
        for (text, word) in state.words {
            if let key = word.pinyin {
                index[key, default: []].insert(text)
            }
            let short = word.short ?? Self.deriveShort(from: word.pinyin)
            if let short {
                if state.words[text]?.short == nil {
                    state.words[text]?.short = short
                }
                shortIndex[short, default: []].insert(text)
            }
        }
        sortedKeysDirty = true
    }

    private func insertSortedKeyLocked(_ key: String) {
        if sortedKeysDirty { return }
        let pos = Self.lowerBound(in: sortedKeys, key: key)
        if pos < sortedKeys.count && sortedKeys[pos] == key { return }
        sortedKeys.insert(key, at: pos)
    }

    private func removeSortedKeyLocked(_ key: String) {
        if sortedKeysDirty { return }
        let pos = Self.lowerBound(in: sortedKeys, key: key)
        if pos < sortedKeys.count && sortedKeys[pos] == key {
            sortedKeys.remove(at: pos)
        }
    }

    private func scheduleDebouncedFlushLocked() {
        flushWorkItem?.cancel()
        let item = DispatchWorkItem { [weak self] in
            self?.performFlush()
        }
        flushWorkItem = item
        persistQueue.asyncAfter(deadline: .now() + Self.flushDebounceSeconds, execute: item)
    }

    /// Synchronously persists any pending debounced writes to disk.
    /// Call from viewWillDisappear / didEnterBackground so no learned words are lost.
    func flush() {
        stateLock.lock()
        flushWorkItem?.cancel()
        flushWorkItem = nil
        let needsFlush = dirty || !pendingMutations.isEmpty
        stateLock.unlock()
        guard needsFlush else { return }
        persistQueue.sync {
            self.performFlush()
        }
    }

    // The extension and host have separate caches. Lock a stable sibling file
    // across reload, mutation replay and atomic replacement, strictly off the read path.
    private func performFlush() {
        stateLock.lock()
        flushWorkItem?.cancel()
        flushWorkItem = nil
        guard dirty || !pendingMutations.isEmpty else {
            stateLock.unlock()
            return
        }
        let mutations = pendingMutations
        pendingMutations.removeAll(keepingCapacity: true)
        dirty = false
        let localStateCopy = state
        let expectedInode = inode
        stateLock.unlock()

        let fd = open(file.appendingPathExtension("lock").path, O_CREAT | O_RDWR, 0o600)
        guard fd >= 0 else {
            restoreDirtyMutations(mutations)
            return
        }
        defer { close(fd) }
        guard flock(fd, LOCK_EX) == 0 else {
            restoreDirtyMutations(mutations)
            return
        }

        do {
            let diskID = fileID
            let encoded: Data
            var mergedFromDisk = false
            if diskID == expectedInode {
                encoded = try JSONEncoder().encode(localStateCopy)
            } else {
                var diskState = try diskID == nil ? State() : JSONDecoder().decode(State.self, from: Data(contentsOf: file))
                applyMutations(mutations, to: &diskState)
                encoded = try JSONEncoder().encode(diskState)
                stateLock.lock()
                state = diskState
                rebuildIndicesLocked()
                rebuildSnapshotLocked()
                stateLock.unlock()
                mergedFromDisk = true
            }
            try encoded.write(to: file, options: .atomic)
            let newInode = fileID
            stateLock.lock()
            inode = newInode
            if mergedFromDisk {
                dirty = !pendingMutations.isEmpty
            }
            stateLock.unlock()
        } catch {
            stateLock.lock()
            inode = nil
            pendingMutations.insert(contentsOf: mutations, at: 0)
            dirty = true
            stateLock.unlock()
        }
    }

    private func restoreDirtyMutations(_ mutations: [PendingMutation]) {
        stateLock.lock()
        pendingMutations.insert(contentsOf: mutations, at: 0)
        dirty = true
        stateLock.unlock()
    }

    private func applyMutations(_ mutations: [PendingMutation], to target: inout State) {
        var pairCount = target.bigrams.values.reduce(0) { $0 + $1.count }
        for mutation in mutations {
            switch mutation {
            case let .word(text, pinyin, short, countDelta, lastUsedAt):
                var word = target.words[text] ?? Record()
                word.touch(lastUsedAt, delta: countDelta)
                if let pinyin {
                    if Self.shouldReplacePinyin(existing: word.pinyin, existingShort: word.short, incoming: pinyin) {
                        word.pinyin = pinyin
                        word.short = short ?? Self.deriveShort(from: pinyin)
                    }
                }
                target.words[text] = word
                if target.words.count > Self.maxWords,
                   let cold = target.words.min(by: { Self.colder($0.value, $1.value) }) {
                    target.words[cold.key] = nil
                }
            case let .bigram(prev, text, countDelta, lastUsedAt):
                var row = target.bigrams[prev] ?? [:]
                if row[text] == nil { pairCount += 1 }
                row[text, default: Record()].touch(lastUsedAt, delta: countDelta)
                if row.count > Self.maxBigramRow,
                   let cold = row.min(by: { Self.colder($0.value, $1.value) }) {
                    row[cold.key] = nil
                    pairCount -= 1
                }
                target.bigrams[prev] = row
                if pairCount > Self.maxBigrams {
                    Self.evictPair(from: &target, pairs: &pairCount)
                }
            case let .synced(text, count, lastUsedAt):
                guard let word = target.words[text], count <= word.count,
                      count > word.syncedCount, lastUsedAt <= word.lastUsedAt else { continue }
                target.words[text]?.syncedCount = count
            }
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

    private static func shouldReplacePinyin(existing: String?, existingShort: String?, incoming: String) -> Bool {
        guard let existing else { return true }
        if existing == incoming { return false }
        // Never overwrite a full learned pinyin with an abbreviation or prefix used to recall it.
        if incoming.utf8.count < existing.utf8.count {
            if existingShort == incoming || existing.hasPrefix(incoming) {
                return false
            }
        }
        return true
    }

    private static func colder(_ a: Record, _ b: Record) -> Bool {
        (a.count, a.lastUsedAt) < (b.count, b.lastUsedAt)
    }

    private static func lowerBound(in array: [String], key: String) -> Int {
        var low = 0
        var high = array.count
        while low < high {
            let mid = low + (high - low) / 2
            if array[mid] < key {
                low = mid + 1
            } else {
                high = mid
            }
        }
        return low
    }

    private func unindexLocked(_ text: String, _ key: String?, _ short: String?) {
        if let key {
            index[key]?.remove(text)
            if index[key]?.isEmpty == true {
                index[key] = nil
                removeSortedKeyLocked(key)
            }
        }
        if let short {
            shortIndex[short]?.remove(text)
            if shortIndex[short]?.isEmpty == true {
                shortIndex[short] = nil
            }
        }
    }

    func recordCommit(text: String, pinyin: String?, prevContext: String?, secure: Bool) {
        guard !secure, Self.valid(text) else { return }
        let now = Int64(Date().timeIntervalSince1970)
        let normalizedKey = Self.key(pinyin)
        let explicitShort = Self.deriveShort(from: pinyin)

        stateLock.lock()
        var word = state.words[text] ?? Record()
        word.touch(now)
        var effectiveKey: String?
        var effectiveShort: String?
        if let normalizedKey,
           Self.shouldReplacePinyin(existing: word.pinyin, existingShort: word.short, incoming: normalizedKey) {
            unindexLocked(text, word.pinyin, word.short)
            word.pinyin = normalizedKey
            let derived = explicitShort ?? Self.deriveShort(from: normalizedKey)
            word.short = derived
            if index[normalizedKey] == nil {
                index[normalizedKey] = [text]
                insertSortedKeyLocked(normalizedKey)
            } else {
                index[normalizedKey]?.insert(text)
            }
            if let derived {
                shortIndex[derived, default: []].insert(text)
            }
            effectiveKey = normalizedKey
            effectiveShort = derived
        } else if let existingKey = word.pinyin, word.short == nil,
                  let derived = Self.deriveShort(from: existingKey) {
            word.short = derived
            shortIndex[derived, default: []].insert(text)
        }
        state.words[text] = word
        pendingMutations.append(.word(text: text, pinyin: effectiveKey, short: effectiveShort, countDelta: 1, lastUsedAt: now))
        if state.words.count > Self.maxWords,
           let cold = state.words.min(by: { Self.colder($0.value, $1.value) }) {
            unindexLocked(cold.key, cold.value.pinyin, cold.value.short)
            state.words[cold.key] = nil
        }

        if let context = prevContext {
            let prev = String(context.suffix(4))
            if Self.valid(prev) {
                var row = state.bigrams[prev] ?? [:]
                if row[text] == nil { pairs += 1 }
                row[text, default: Record()].touch(now)
                if row.count > Self.maxBigramRow,
                   let cold = row.min(by: { Self.colder($0.value, $1.value) }) {
                    row[cold.key] = nil
                    pairs -= 1
                }
                state.bigrams[prev] = row
                if pairs > Self.maxBigrams {
                    Self.evictPair(from: &state, pairs: &pairs)
                }
                pendingMutations.append(.bigram(prev: prev, text: text, countDelta: 1, lastUsedAt: now))
            }
        }

        dirty = true
        rebuildSnapshotLocked()
        scheduleDebouncedFlushLocked()
        stateLock.unlock()
    }

    private static func evictPair(from target: inout State, pairs: inout Int) {
        var cold: (String, String, Record)?
        for (prev, row) in target.bigrams {
            for (next, record) in row {
                if let current = cold, !Self.colder(record, current.2) { continue }
                cold = (prev, next, record)
            }
        }
        if let (prev, next, _) = cold {
            target.bigrams[prev]?[next] = nil
            if target.bigrams[prev]?.isEmpty == true { target.bigrams[prev] = nil }
            pairs -= 1
        }
    }

    func boostCandidates(pinyin: String, base: [(text: String, score: Int)]) -> [(text: String, score: Int)] {
        let snap = currentSnapshot()
        guard let key = Self.key(pinyin) else { return base }
        let exactMatches = snap.index[key]
        let shortMatches = key.utf8.count >= 2 ? snap.shortIndex[key] : nil
        guard exactMatches != nil || shortMatches != nil else { return base }
        let now = Int64(Date().timeIntervalSince1970)
        return base.map { text, score in
            let hit = (exactMatches?.contains(text) == true) || (shortMatches?.contains(text) == true)
            let bonus = hit ? (snap.words[text]?.bonus(now) ?? 0) : 0
            return (text, min(score, Int.max - bonus) + bonus)
        }
    }

    func learnedMatches(forPinyin pinyin: String, limit: Int) -> [LearnedMatch] {
        let snap = currentSnapshot()
        guard limit > 0, let key = Self.key(pinyin) else { return [] }
        let now = Int64(Date().timeIntervalSince1970)
        var result = [LearnedMatch]()
        var seen = Set<String>()
        result.reserveCapacity(limit)

        func rank(_ texts: Set<String>) -> [String] {
            texts.sorted { lhs, rhs in
                let lb = snap.words[lhs]?.bonus(now) ?? 0
                let rb = snap.words[rhs]?.bonus(now) ?? 0
                if lb != rb { return lb > rb }
                return lhs < rhs
            }
        }

        // 1. Exact full pinyin matches
        if let exact = snap.index[key] {
            for word in rank(exact) where seen.insert(word).inserted {
                result.append(LearnedMatch(text: word, kind: .exact))
                if result.count == limit { return result }
            }
        }

        guard key.utf8.count >= 2 else { return result }

        // 2. Short (initials) matches, e.g. "xlsjk" -> "向量数据库"
        if let shorts = snap.shortIndex[key] {
            for word in rank(shorts) where seen.insert(word).inserted {
                result.append(LearnedMatch(text: word, kind: .short))
                if result.count == limit { return result }
            }
        }

        // 3. Prefix matches over sorted full pinyin keys, e.g. "xiangliang" -> "向量数据库"
        let start = Self.lowerBound(in: snap.sortedKeys, key: key)
        var prefixPool = Set<String>()
        var idx = start
        var scanned = 0
        while idx < snap.sortedKeys.count && scanned < 64 {
            let candidateKey = snap.sortedKeys[idx]
            guard candidateKey.hasPrefix(key) else { break }
            if candidateKey != key, let texts = snap.index[candidateKey] {
                for word in texts where !seen.contains(word) {
                    prefixPool.insert(word)
                }
            }
            idx += 1
            scanned += 1
        }
        if !prefixPool.isEmpty {
            for word in rank(prefixPool) where seen.insert(word).inserted {
                result.append(LearnedMatch(text: word, kind: .prefix))
                if result.count == limit { return result }
            }
        }

        return result
    }

    func learnedWords(forPinyin pinyin: String, limit: Int) -> [String] {
        learnedMatches(forPinyin: pinyin, limit: limit).map(\.text)
    }

    func wordCount() -> Int {
        currentSnapshot().words.count
    }

    func unsyncedWordCount() -> Int {
        currentSnapshot().words.values.reduce(0) { partial, record in
            partial + (record.syncedCount == 0 ? 1 : 0)
        }
    }

    func associations(after prevContext: String, limit: Int) -> [String] {
        let snap = currentSnapshot()
        guard limit > 0 else { return [] }
        var result: [String] = []
        for size in (1...4).reversed() {
            guard let row = snap.bigrams[String(prevContext.suffix(size))] else { continue }
            for item in row.sorted(by: { Self.colder($1.value, $0.value) }) where !result.contains(item.key) {
                result.append(item.key)
                if result.count == limit { return result }
            }
        }
        return result
    }

    func pendingSyncEntries(limit: Int) -> [SyncEntry] {
        guard limit > 0 else { return [] }
        stateLock.lock()
        if !dirty && pendingMutations.isEmpty {
            do {
                try reloadLocked()
                rebuildSnapshotLocked()
            } catch {
                stateLock.unlock()
                return []
            }
        }
        stateLock.unlock()
        let snap = currentSnapshot()
        let pending = snap.words.filter { text, word in
            word.count >= 2 && word.count > word.syncedCount && Self.syncable(text)
        }
        return pending.sorted { Self.colder($1.value, $0.value) }.prefix(limit).map { text, word in
            SyncEntry(text: text, pinyin: word.pinyin, count: word.count, lastUsedAt: word.lastUsedAt)
        }
    }

    func markSynced(_ entries: [SyncEntry]) {
        guard !entries.isEmpty else { return }
        stateLock.lock()
        var changed = false
        for entry in entries {
            guard let word = state.words[entry.text], entry.count <= word.count,
                  entry.count > word.syncedCount, entry.lastUsedAt <= word.lastUsedAt else { continue }
            state.words[entry.text]?.syncedCount = entry.count
            pendingMutations.append(.synced(text: entry.text, count: entry.count, lastUsedAt: entry.lastUsedAt))
            changed = true
        }
        if changed {
            dirty = true
            rebuildSnapshotLocked()
        }
        stateLock.unlock()
        if changed {
            flush()
        }
    }

    // MARK: - Initials (Short Pinyin) Extraction

    static func deriveShort(from pinyin: String?) -> String? {
        guard let pinyin else { return nil }
        let lowered = pinyin.lowercased()
        if lowered.contains("'") || lowered.contains(" ") {
            var initials = ""
            for part in lowered.split(whereSeparator: { $0 == "'" || $0 == " " }) {
                if let first = part.utf8.first, (97...122).contains(first) {
                    initials.append(Character(UnicodeScalar(first)))
                }
            }
            return initials.isEmpty ? nil : initials
        }
        let clean = lowered.filter { let b = $0.asciiValue ?? 0; return b >= 97 && b <= 122 }
        guard !clean.isEmpty, clean.utf8.count <= 72 else { return nil }
        let bytes = Array(clean.utf8)
        let n = bytes.count
        // Dynamic-programming shortest-syllable segmentation (avoids greedy traps like "rengong" -> "reng"+"o"+"n"+"g").
        var dpCost = Array(repeating: Int.max / 4, count: n + 1)
        var dpNext = Array(repeating: 0, count: n + 1)
        dpCost[n] = 0
        for i in stride(from: n - 1, through: 0, by: -1) {
            let maxLen = min(6, n - i)
            var bestCost = 1000 + dpCost[i + 1]
            var bestNext = i + 1
            for len in 1...maxLen {
                let slice = String(bytes: bytes[i..<(i + len)], encoding: .ascii) ?? ""
                guard mandarinSyllables.contains(slice) else { continue }
                let isBareVowel = (len == 1)
                let stepCost = (isBareVowel && i > 0 ? 14 : 10)
                let candidate = stepCost + dpCost[i + len]
                // On ties, prefer the longer valid syllable (e.g., "ping"+"an" over "pin"+"gan" at end).
                if candidate < bestCost || (candidate == bestCost && i + len > bestNext) {
                    bestCost = candidate
                    bestNext = i + len
                }
            }
            dpCost[i] = bestCost
            dpNext[i] = bestNext
        }
        var initials = ""
        var pos = 0
        while pos < n {
            initials.append(Character(UnicodeScalar(bytes[pos])))
            pos = max(pos + 1, dpNext[pos])
        }
        return initials.isEmpty ? nil : initials
    }

    private static let mandarinSyllables: Set<String> = [
        "a", "ai", "an", "ang", "ao",
        "ba", "bai", "ban", "bang", "bao", "bei", "ben", "beng", "bi", "bian", "biao", "bie", "bin", "bing", "bo", "bu",
        "ca", "cai", "can", "cang", "cao", "ce", "cen", "ceng", "cha", "chai", "chan", "chang", "chao", "che", "chen", "cheng", "chi", "chong", "chou", "chu", "chua", "chuai", "chuan", "chuang", "chui", "chun", "chuo", "ci", "cong", "cou", "cu", "cuan", "cui", "cun", "cuo",
        "da", "dai", "dan", "dang", "dao", "de", "dei", "den", "deng", "di", "dia", "dian", "diao", "die", "ding", "diu", "dong", "dou", "du", "duan", "dui", "dun", "duo",
        "e", "ei", "en", "eng", "er",
        "fa", "fan", "fang", "fei", "fen", "feng", "fiao", "fo", "fou", "fu",
        "ga", "gai", "gan", "gang", "gao", "ge", "gei", "gen", "geng", "gong", "gou", "gu", "gua", "guai", "guan", "guang", "gui", "gun", "guo",
        "ha", "hai", "han", "hang", "hao", "he", "hei", "hen", "heng", "hong", "hou", "hu", "hua", "huai", "huan", "huang", "hui", "hun", "huo",
        "ji", "jia", "jian", "jiang", "jiao", "jie", "jin", "jing", "jiong", "jiu", "ju", "juan", "jue", "jun",
        "ka", "kai", "kan", "kang", "kao", "ke", "kei", "ken", "keng", "kong", "kou", "ku", "kua", "kuai", "kuan", "kuang", "kui", "kun", "kuo",
        "la", "lai", "lan", "lang", "lao", "le", "lei", "leng", "li", "lia", "lian", "liang", "liao", "lie", "lin", "ling", "liu", "lo", "long", "lou", "lu", "luan", "lue", "lun", "luo", "lv", "lve",
        "ma", "mai", "man", "mang", "mao", "me", "mei", "men", "meng", "mi", "mian", "miao", "mie", "min", "ming", "miu", "mo", "mou", "mu",
        "na", "nai", "nan", "nang", "nao", "ne", "nei", "nen", "neng", "ni", "nian", "niang", "niao", "nie", "nin", "ning", "niu", "nong", "nou", "nu", "nuan", "nue", "nuo", "nv", "nve",
        "o", "ou",
        "pa", "pai", "pan", "pang", "pao", "pei", "pen", "peng", "pi", "pian", "piao", "pie", "pin", "ping", "po", "pou", "pu",
        "qi", "qia", "qian", "qiang", "qiao", "qie", "qin", "qing", "qiong", "qiu", "qu", "quan", "que", "qun",
        "ran", "rang", "rao", "re", "ren", "reng", "ri", "rong", "rou", "ru", "ruan", "rui", "run", "ruo",
        "sa", "sai", "san", "sang", "sao", "se", "sen", "seng", "sha", "shai", "shan", "shang", "shao", "she", "shei", "shen", "sheng", "shi", "shou", "shu", "shua", "shuai", "shuan", "shuang", "shui", "shun", "shuo", "si", "song", "sou", "su", "suan", "sui", "sun", "suo",
        "ta", "tai", "tan", "tang", "tao", "te", "tei", "teng", "ti", "tian", "tiao", "tie", "ting", "tong", "tou", "tu", "tuan", "tui", "tun", "tuo",
        "wa", "wai", "wan", "wang", "wei", "wen", "weng", "wo", "wu",
        "xi", "xia", "xian", "xiang", "xiao", "xie", "xin", "xing", "xiong", "xiu", "xu", "xuan", "xue", "xun",
        "ya", "yan", "yang", "yao", "ye", "yi", "yin", "ying", "yo", "yong", "you", "yu", "yuan", "yue", "yun",
        "za", "zai", "zan", "zang", "zao", "ze", "zei", "zen", "zeng", "zha", "zhai", "zhan", "zhang", "zhao", "zhe", "zhei", "zhen", "zheng", "zhi", "zhong", "zhou", "zhu", "zhua", "zhuai", "zhuan", "zhuang", "zhui", "zhun", "zhuo", "zi", "zong", "zou", "zu", "zuan", "zui", "zun", "zuo"
    ]
}
