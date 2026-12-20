import Foundation

struct PinyinCandidate {
    let text: String, consumed: Int, last: String, generation: Int
}

struct PinyinDecoder {
    let base: MPYFile?
    let personal: MPYFile?
    let english: MPYFile?
    let assoc: AssocPack?
    let domains: [MPYFile]

    init(base: MPYFile?, personal: MPYFile?, english: MPYFile? = nil,
         assoc: AssocPack? = nil, domains: [MPYFile] = []) {
        self.base = base
        self.personal = personal
        self.english = english
        self.assoc = assoc
        self.domains = Array(domains.prefix(4))
    }

    private struct Entry {
        let text: String, baseID: Int?, personalID: Int?, freq: Int, bonus: Int, pinned: Bool
        let short: Bool
        var score: Int { 64 * (Int.bitWidth - 1 - freq.leadingZeroBitCount) - 1152 + bonus - (short ? 192 : 0) }
    }

    private final class Path {
        let previous: Path?
        let last: String, score: Int, count: Int
        var text: String { (previous?.text ?? "") + (count == 0 ? "" : last) }

        init(_ last: String, score: Int = 0, previous: Path? = nil) {
            self.previous = previous
            self.last = last
            self.score = score
            count = (previous?.count ?? -1) + 1
        }

        func better(_ other: Path) -> Bool {
            if score != other.score { return score > other.score }
            if count != other.count { return count < other.count }
            return text.utf8.lexicographicallyPrecedes(other.text.utf8)
        }
    }

    private func merge(_ regular: [MPYFile.Word], _ custom: [MPYFile.Word],
                       domainWords: [MPYFile.Word], short: Bool) throws -> [Entry] {
        var items = [String: Entry]()
        var domainBest = [String: MPYFile.Word]()
        for w in domainWords {
            if let existing = domainBest[w.text] {
                if w.freq > existing.freq { domainBest[w.text] = w }
            } else {
                domainBest[w.text] = w
            }
        }
        let all = regular + domainWords + custom
        for word in all where items[word.text] == nil {
            let b = try regular.first { $0.text == word.text } ?? base?.find(word.text)
            let p = try custom.first { $0.text == word.text } ?? personal?.find(word.text)
            let d = domainBest[word.text]
            let domainBonus = d != nil ? 96 : 0
            let freq = max(b?.freq ?? 0, max(p?.freq ?? 0, d?.freq ?? 0))
            let bonus = max(b?.bonus ?? 0, max(p?.bonus ?? 0, domainBonus))
            items[word.text] = Entry(text: word.text, baseID: b?.id, personalID: p?.id,
                freq: freq, bonus: bonus,
                pinned: p?.pinned == true || b?.pinned == true, short: short)
        }
        return items.values.sorted(by: staticOrder)
    }

    private func staticOrder(_ a: Entry, _ b: Entry) -> Bool {
        if a.bonus != b.bonus { return a.bonus > b.bonus }
        if a.freq != b.freq { return a.freq > b.freq }
        return a.text.utf8.lexicographicallyPrecedes(b.text.utf8)
    }

    func next(_ last: String, generation: Int) throws -> [PinyinCandidate] {
        var results = [PinyinCandidate]()
        var seen = Set<String>()
        func add(_ text: String) {
            if seen.insert(text).inserted {
                results.append(PinyinCandidate(text: text, consumed: 0, last: text, generation: generation))
            }
        }
        if let assoc {
            for (text, _) in try assoc.next(last, limit: 16) {
                add(text)
            }
        }
        if results.count < 16 {
            for (word, _) in try base?.next(last, 16) ?? [] {
                add(word.text)
                if results.count >= 16 { break }
            }
        }
        if results.count < 16 && !domains.isEmpty {
            for pack in domains {
                for (word, _) in try pack.next(last, 16) {
                    add(word.text)
                    if results.count >= 16 { break }
                }
                if results.count >= 16 { break }
            }
        }
        return results
    }

    private static func hasUpperASCII(_ text: String) -> Bool {
        text.utf8.contains { (65...90).contains($0) }
    }

    private static func englishScore(_ word: MPYFile.Word) -> Int {
        let baseScore = 64 * (Int.bitWidth - 1 - max(1, word.freq).leadingZeroBitCount) - 1152
        return baseScore + (hasUpperASCII(word.text) ? 64 : -192)
    }

    func decode(_ raw: String, previous: String = "", generation: Int = 0, limit: Int = 32) throws -> [PinyinCandidate] {
        let keys = Array(raw.utf8)
        guard (1...64).contains(keys.count), keys.allSatisfy({ $0 == 39 || (97...122).contains($0) }) else { return [] }
        let topLimit = max(16, limit)
        var paths = [[Path]](repeating: [], count: keys.count + 1)
        paths[0] = [Path(previous)]
        var whole = [PinyinCandidate](), prefix = [PinyinCandidate](), pinned = [PinyinCandidate]()
        var englishExact = [PinyinCandidate](), englishCompletions = [PinyinCandidate]()

        func candidate(_ text: String, _ count: Int, _ last: String) -> PinyinCandidate {
            PinyinCandidate(text: text, consumed: count, last: last, generation: generation)
        }
        func retain(_ path: Path, at end: Int) {
            if let index = paths[end].firstIndex(where: { $0.last == path.last }) {
                guard path.better(paths[end][index]) else { return }
                paths[end].remove(at: index)
            }
            let index = paths[end].firstIndex { path.better($0) } ?? paths[end].count
            if index < 8 {
                paths[end].insert(path, at: index)
                if paths[end].count > 8 { paths[end].removeLast() }
            }
        }
        for start in keys.indices where !paths[start].isEmpty {
            try Task.checkCancellation()
            if keys[start] == 39 {
                for path in paths[start] { retain(path, at: start + 1) }
                continue
            }
            let initial = paths[start].first?.count == 0
            let transitions = try paths[start].map { path -> [(Int, Int)] in
                guard !path.last.isEmpty, let base, let word = try base.find(path.last) else { return [] }
                return try base.successors(word.id)
            }
            var zhMatchedPrefix = true
            var enMatchedPrefix = english != nil
            for end in (start + 1)...keys.count {
                if keys[end - 1] == 39 { break }
                let key = String(decoding: keys[start..<end], as: UTF8.self)
                let complete = initial && end == keys.count
                var exact = [Entry](), completions = [Entry]()
                var exactWords = Set<String>()
                var matched = false

                if zhMatchedPrefix {
                    for short in [false, true] {
                        let fetchLimit = initial ? topLimit : 16
                        let regular = try base?.lookup(key, short: short, complete: complete, limit: fetchLimit)
                        let custom = try personal?.lookup(key, short: short, complete: complete, limit: fetchLimit)
                        var domainExact = [MPYFile.Word]()
                        var domainComp = [MPYFile.Word]()
                        var domainMatched = false
                        for pack in domains {
                            let d = try pack.lookup(key, short: short, complete: complete, limit: fetchLimit)
                            if d.hasPrefix { domainMatched = true }
                            if !d.exact.isEmpty { domainExact += d.exact }
                            if complete && !d.completions.isEmpty { domainComp += d.completions }
                        }
                        matched = matched || regular?.hasPrefix == true || custom?.hasPrefix == true || domainMatched
                        let entries = try merge(regular?.exact ?? [], custom?.exact ?? [], domainWords: domainExact, short: short)
                            .filter { exactWords.insert($0.text).inserted }
                        exact += entries.prefix(fetchLimit)
                        if complete {
                            completions += try merge(regular?.completions ?? [], custom?.completions ?? [], domainWords: domainComp, short: false)
                        }
                        for entry in entries.prefix(16) {
                            for (i, path) in paths[start].enumerated() {
                                let weight = transitions[i].first { $0.0 == entry.baseID }?.1 ?? 0
                                let splitPenalty = path.count > 0 ? 768 : 0
                                let score = path.score + entry.score + weight - splitPenalty
                                retain(Path(entry.text, score: score, previous: path), at: end)
                            }
                        }
                    }
                    if !matched { zhMatchedPrefix = false }
                }

                // Seamless bilingual mixed input: allow English words (e.g. GitHub, Docker, AI)
                // inside Chinese typing and mixed segmentation (e.g. aimoxing -> AI模型, yongdocker -> 用Docker).
                if enMatchedPrefix, let english {
                    let enRes = try english.lookup(key, short: false, complete: complete, limit: complete ? 8 : 4)
                    if !enRes.hasPrefix {
                        enMatchedPrefix = false
                    } else {
                        if end - start >= 2 {
                            for word in enRes.exact.prefix(4) {
                                let eScore = Self.englishScore(word)
                                for path in paths[start] {
                                    let splitPenalty = path.count > 0 ? 768 : 0
                                    let score = path.score + eScore - splitPenalty
                                    retain(Path(word.text, score: score, previous: path), at: end)
                                }
                            }
                        }
                        if complete {
                            englishExact = enRes.exact.map { candidate($0.text, keys.count, $0.text) }
                            if keys.count >= 3 {
                                englishCompletions = enRes.completions.prefix(6).map { candidate($0.text, keys.count, $0.text) }
                            }
                        }
                    }
                }

                if !zhMatchedPrefix && !enMatchedPrefix { break }
                guard initial, matched else { continue }
                var consumed = end
                while consumed < keys.count && keys[consumed] == 39 { consumed += 1 }
                func ranked(_ a: Entry, _ b: Entry) -> Bool {
                    let left = a.score + (transitions[0].first { $0.0 == a.baseID }?.1 ?? 0)
                    let right = b.score + (transitions[0].first { $0.0 == b.baseID }?.1 ?? 0)
                    if left != right { return left > right }
                    return a.text.utf8.lexicographicallyPrecedes(b.text.utf8)
                }
                exact.sort { $0.short == $1.short ? ranked($0, $1) : !$0.short }
                let choices = exact.map { candidate($0.text, consumed, $0.text) }
                if consumed == keys.count {
                    pinned = exact.filter { $0.pinned }.map { candidate($0.text, consumed, $0.text) }
                    let unique = completions.filter { exactWords.insert($0.text).inserted }
                    let compLimit = topLimit > 32 ? min(topLimit, 48) : 32
                    let top = unique.sorted(by: staticOrder).prefix(compLimit)
                    whole = choices + top.sorted(by: ranked).map { candidate($0.text, consumed, $0.text) }
                } else if !choices.isEmpty { prefix = choices }
            }
        }
        var result = pinned
        if let best = paths[keys.count].first, best.count > 0 {
            result.append(candidate(best.text, keys.count, best.last))
        }
        if !englishExact.isEmpty {
            if whole.isEmpty {
                result += englishExact
            } else {
                // Keep top Chinese candidate first, surface exact English/tech term in top slots.
                if let firstWhole = whole.first {
                    result.append(firstWhole)
                    result += englishExact.prefix(2)
                    result += whole.dropFirst()
                    result += englishExact.dropFirst(2)
                } else {
                    result += englishExact
                }
            }
        } else {
            result += whole
        }
        if whole.isEmpty && !englishCompletions.isEmpty {
            result += englishCompletions
        }
        result += prefix
        if !englishCompletions.isEmpty && !whole.isEmpty {
            result += englishCompletions.prefix(2)
        }
        if result.isEmpty { result.append(candidate(raw, keys.count, "")) }
        var seen = [Int: Set<String>]()
        return result.filter { seen[$0.consumed, default: []].insert($0.text).inserted }
    }

    // MARK: - Offline English Completion & Light Typo Correction

    private static let qwertyNeighbors: [UInt8: [UInt8]] = [
        97: [113, 119, 115, 122],       // a: q w s z
        98: [118, 103, 104, 110],       // b: v g h n
        99: [120, 100, 102, 118],       // c: x d f v
        100: [115, 101, 114, 102, 99, 120], // d
        101: [119, 115, 100, 114],      // e
        102: [100, 114, 116, 103, 118, 99], // f
        103: [102, 116, 121, 104, 98, 118], // g
        104: [103, 121, 117, 106, 110, 98], // h
        105: [117, 106, 107, 111],      // i
        106: [104, 117, 105, 107, 109, 110], // j
        107: [106, 105, 111, 108, 109], // k
        108: [107, 111, 112],           // l
        109: [110, 106, 107],           // m
        110: [98, 104, 106, 109],       // n
        111: [105, 107, 108, 112],      // o
        112: [111, 108],                // p
        113: [119, 97],                 // q
        114: [101, 100, 102, 116],      // r
        115: [97, 119, 101, 100, 120, 122], // s
        116: [114, 102, 103, 121],      // t
        117: [121, 104, 106, 105],      // u
        118: [99, 102, 103, 98],        // v
        119: [113, 97, 115, 101],       // w
        120: [122, 115, 100, 99],       // x
        121: [116, 103, 104, 117],      // y
        122: [97, 115, 120]             // z
    ]

    private static func formatEnglish(_ candidate: String, like raw: String) -> String {
        // Preserve brand / mixed casing from dictionary (e.g. GitHub, iPhone, ChatGPT, iOS).
        if hasUpperASCII(candidate) { return candidate }
        if raw.count >= 2 && raw == raw.uppercased() { return candidate.uppercased() }
        if raw.first?.isUppercase == true {
            return candidate.prefix(1).uppercased() + candidate.dropFirst()
        }
        return candidate
    }

    func decodeEnglish(_ raw: String, limit: Int = 8) throws -> [String] {
        guard let english, limit > 0, (1...48).contains(raw.utf8.count) else { return [] }
        let lower = raw.lowercased()
        let bytes = Array(lower.utf8)
        guard bytes.allSatisfy({ (97...122).contains($0) }) else { return [] }

        var results = [String]()
        var seen = Set<String>()
        func add(_ word: String) {
            let formatted = Self.formatEnglish(word, like: raw)
            if seen.insert(formatted).inserted {
                results.append(formatted)
            }
        }

        let res = try english.lookup(lower, short: false, complete: true, limit: limit)
        for w in res.exact {
            add(w.text)
            if results.count >= limit { return results }
        }
        for w in res.completions {
            add(w.text)
            if results.count >= limit { return results }
        }

        // Light 1-edit typo correction for len >= 4 when exact match didn't already hit (or few results).
        let isAllCapsAcronym = raw.count >= 2 && raw == raw.uppercased()
        if res.exact.isEmpty && bytes.count >= 4 && !isAllCapsAcronym && results.count < limit {
            var variants = [String]()
            var seenKeys = Set<String>([lower])
            func pushVariant(_ arr: [UInt8]) {
                guard variants.count < 64 else { return }
                let s = String(decoding: arr, as: UTF8.self)
                if seenKeys.insert(s).inserted { variants.append(s) }
            }
            // 1. Adjacent transpositions (highest signal for fast two-thumb typing)
            for i in 0..<(bytes.count - 1) where bytes[i] != bytes[i + 1] {
                var copy = bytes
                copy.swapAt(i, i + 1)
                pushVariant(copy)
            }
            // 2. Single character deletion (fat-finger extra key)
            for i in 0..<bytes.count {
                var copy = bytes
                copy.remove(at: i)
                pushVariant(copy)
            }
            // 3. QWERTY neighbor substitution
            for i in 0..<bytes.count {
                if let neighbors = Self.qwertyNeighbors[bytes[i]] {
                    for n in neighbors {
                        var copy = bytes
                        copy[i] = n
                        pushVariant(copy)
                    }
                }
            }
            var corrections = [MPYFile.Word]()
            for key in variants {
                try Task.checkCancellation()
                let hit = try english.lookup(key, short: false, complete: false, limit: 2)
                corrections += hit.exact
            }
            corrections.sort { a, b in
                if a.freq != b.freq { return a.freq > b.freq }
                return a.text.utf8.lexicographicallyPrecedes(b.text.utf8)
            }
            for w in corrections {
                add(w.text)
                if results.count >= limit { break }
            }
        }
        return results
    }
}
