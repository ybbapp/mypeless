import Foundation

struct PinyinCandidate: Equatable {
    let text: String, consumed: Int, last: String, generation: Int
    let isAI: Bool

    init(text: String, consumed: Int, last: String, generation: Int, isAI: Bool = false) {
        self.text = text
        self.consumed = consumed
        self.last = last
        self.generation = generation
        self.isAI = isAI
    }
}

struct PinyinDecoder {
    let base: MPYFile?
    let personal: MPYFile?
    let english: MPYFile?
    let assoc: AssocPack?
    let domains: [MPYFile]
    let lm: LanguageModelPack?

    private let sessionCache = SessionPrefixCache()

    init(base: MPYFile?, personal: MPYFile?, english: MPYFile? = nil,
         assoc: AssocPack? = nil, domains: [MPYFile] = [], lm: LanguageModelPack? = nil) {
        self.base = base
        self.personal = personal
        self.english = english
        self.assoc = assoc
        self.domains = Array(domains.prefix(4))
        self.lm = lm
    }

    private struct Entry {
        let text: String, baseID: Int?, personalID: Int?, freq: Int, bonus: Int, pinned: Bool
        let short: Bool
        var score: Int { 64 * (Int.bitWidth - 1 - freq.leadingZeroBitCount) - 1152 + bonus - (short ? 192 : 0) }
    }

    private final class Path {
        let previous: Path?
        let last: String, score: Int, count: Int
        let keyStart: Int, keyEnd: Int
        let midShort: Bool, hasMidShort: Bool
        // baseID: >= 0 known base-zh word ID, -1 known absent from base-zh, -2 unresolved (fallback to base.find).
        let baseID: Int32
        // lmID: >= 0 known lm-zh unigram ID, -1 OOV / empty / no LM.
        let lmID: Int32

        var text: String {
            guard count > 0 else { return "" }
            if count == 1 { return last }
            var parts = [String]()
            parts.reserveCapacity(count)
            var totalBytes = 0
            var cur: Path? = self
            while let node = cur, node.count > 0 {
                parts.append(node.last)
                totalBytes &+= node.last.utf8.count
                cur = node.previous
            }
            var out = String()
            out.reserveCapacity(totalBytes)
            for idx in stride(from: parts.count - 1, through: 0, by: -1) {
                out.append(parts[idx])
            }
            return out
        }

        init(_ last: String, score: Int = 0, previous: Path? = nil,
             keyStart: Int = 0, keyEnd: Int = 0, midShort: Bool = false,
             baseID: Int32 = -2, lmID: Int32 = -1) {
            self.previous = previous
            self.last = last
            self.score = score
            self.keyStart = keyStart
            self.keyEnd = keyEnd
            self.midShort = midShort
            self.hasMidShort = (previous?.hasMidShort ?? false) || midShort
            self.baseID = baseID
            self.lmID = lmID
            count = (previous?.count ?? -1) + 1
        }

        @inline(__always)
        func hasSameLast(_ other: Path) -> Bool {
            if baseID >= 0 && other.baseID >= 0 {
                return baseID == other.baseID
            }
            return last == other.last
        }

        @inline(__always)
        static func samePrevLast(_ a: Path?, _ b: Path?) -> Bool {
            if a === b { return true }
            if let pa = a, let pb = b {
                if pa.baseID >= 0 && pb.baseID >= 0 {
                    return pa.baseID == pb.baseID
                }
                return pa.last == pb.last
            }
            return (a?.last ?? "") == (b?.last ?? "")
        }

        @inline(__always)
        func better(_ other: Path) -> Bool {
            if score != other.score { return score > other.score }
            if count != other.count { return count < other.count }
            if previous === other.previous {
                return last.utf8.lexicographicallyPrecedes(other.last.utf8)
            }
            return text.utf8.lexicographicallyPrecedes(other.text.utf8)
        }
    }

    // Lightweight thread-safe single-session prefix DP cache.
    // Retains only the most recent query (raw, previous, topLimit) and reuses
    // completed DP columns [0..<prevLen) when nextRaw extends prevRaw without apostrophes.
    private final class SessionPrefixCache {
        struct Snapshot {
            let raw: [UInt8]
            let previous: String
            let topLimit: Int
            let paths: [[Path]]
            let bestPrefix: [PinyinCandidate]
            let firstSyllableChars: [PinyinCandidate]
            let zhAliveAt: [Bool]
            let enAliveAt: [Bool]
            let lastResult: [PinyinCandidate]
        }

        private let lock = NSLock()
        private var latest: Snapshot?

        func load(raw: [UInt8], previous: String, topLimit: Int) -> (exact: [PinyinCandidate]?, prefix: Snapshot?) {
            lock.lock()
            defer { lock.unlock() }
            guard let snap = latest, snap.previous == previous, snap.topLimit == topLimit else {
                return (nil, nil)
            }
            if snap.raw == raw {
                return (snap.lastResult, nil)
            }
            if !snap.raw.isEmpty && raw.count > snap.raw.count &&
               !snap.raw.contains(39) && !raw.contains(39) &&
               raw.starts(with: snap.raw) {
                return (nil, snap)
            }
            return (nil, nil)
        }

        func store(_ snapshot: Snapshot?) {
            lock.lock()
            latest = snapshot
            lock.unlock()
        }
    }

    private func merge(_ regular: [MPYFile.Word], _ custom: [MPYFile.Word],
                       domainWords: [MPYFile.Word], short: Bool) throws -> [Entry] {
        if regular.isEmpty && custom.isEmpty && domainWords.isEmpty {
            return []
        }
        if domainWords.isEmpty && custom.isEmpty {
            var out = [Entry]()
            out.reserveCapacity(regular.count)
            var strictlyOrdered = true
            for word in regular {
                let entry = Entry(text: word.text, baseID: word.id, personalID: nil,
                                  freq: word.freq, bonus: word.bonus, pinned: word.pinned, short: short)
                if strictlyOrdered, let prev = out.last {
                    if prev.baseID == entry.baseID || !staticOrder(prev, entry) {
                        strictlyOrdered = false
                    }
                }
                out.append(entry)
            }
            if strictlyOrdered {
                return out
            }
            var items = [String: Entry](minimumCapacity: regular.count)
            for entry in out where items[entry.text] == nil {
                items[entry.text] = entry
            }
            return items.values.sorted(by: staticOrder)
        }
        var items = [String: Entry]()
        var regularMap = [String: MPYFile.Word](minimumCapacity: regular.count)
        for w in regular where regularMap[w.text] == nil { regularMap[w.text] = w }
        var customMap = [String: MPYFile.Word](minimumCapacity: custom.count)
        for w in custom where customMap[w.text] == nil { customMap[w.text] = w }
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
            let b = try regularMap[word.text] ?? base?.find(word.text)
            let p = try customMap[word.text] ?? personal?.find(word.text)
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
        try nextForContext(last, generation: generation, extra: [])
    }

    // Cursor-context association: tries longest-to-shortest trailing Han suffixes (4/3/2/1 chars)
    // across optional external/local-learning hook, assoc-zh sidecar, base-zh bigrams, and domains.
    func nextForContext(_ context: String, generation: Int, extra: [String] = [], limit: Int = 16) throws -> [PinyinCandidate] {
        guard limit > 0, !context.isEmpty else { return [] }
        var results = [PinyinCandidate]()
        var seen = Set<String>()
        func add(_ text: String) {
            guard !text.isEmpty, results.count < limit else { return }
            if seen.insert(text).inserted {
                results.append(PinyinCandidate(text: text, consumed: 0, last: text, generation: generation))
            }
        }

        for item in extra {
            add(item)
            if results.count >= limit { return results }
        }

        var queries = ContextAssociationSpec.suffixQueries(from: context, maxChars: 4)
        if queries.isEmpty {
            queries = [context]
        } else if !queries.contains(context) {
            queries.insert(context, at: 0)
        }

        if let assoc {
            for query in queries {
                let hits = try assoc.next(query, limit: limit)
                if !hits.isEmpty {
                    for (text, _) in hits {
                        add(text)
                        if results.count >= limit { return results }
                    }
                    break
                }
            }
        }
        if results.count < limit, let base {
            for query in queries {
                let hits = try base.next(query, limit)
                if !hits.isEmpty {
                    for (word, _) in hits {
                        add(word.text)
                        if results.count >= limit { return results }
                    }
                    break
                }
            }
        }
        if results.count < limit && !domains.isEmpty {
            for query in queries {
                var matchedDomain = false
                for pack in domains {
                    let hits = try pack.next(query, limit)
                    if !hits.isEmpty {
                        matchedDomain = true
                        for (word, _) in hits {
                            add(word.text)
                            if results.count >= limit { return results }
                        }
                    }
                }
                if matchedDomain { break }
            }
        }
        return results
    }

    private static let chineseModeTwoLetterEnglish: Set<String> = [
        "AI", "UI", "UX", "OS", "IP", "PR", "CI", "CD", "DB", "QA",
        "PM", "OK", "VS", "TV", "VR", "AR", "IO", "JS", "TS", "Go",
        "ID", "HR", "VP", "IT", "PC", "KV"
    ]

    private static func hasUpperASCII(_ text: String) -> Bool {
        text.utf8.contains { (65...90).contains($0) }
    }

    private static func hasASCIILetter(_ text: String) -> Bool {
        text.utf8.contains { (65...90).contains($0) || (97...122).contains($0) }
    }

    @inline(__always)
    private static func containsHan(_ text: String) -> Bool {
        if let result = text.utf8.withContiguousStorageIfAvailable({ buf -> Bool in
            let n = buf.count
            var i = 0
            while i < n {
                let b0 = buf[i]
                if b0 < 0x80 {
                    i &+= 1
                    continue
                }
                if b0 < 0xE0 {
                    i &+= 2
                    continue
                }
                if b0 < 0xF0 {
                    if i &+ 2 < n {
                        let v = (UInt32(b0 & 0x0F) << 12) | (UInt32(buf[i &+ 1] & 0x3F) << 6) | UInt32(buf[i &+ 2] & 0x3F)
                        if (v >= 0x4E00 && v <= 0x9FFF) || (v >= 0x3400 && v <= 0x4DBF) || (v >= 0xF900 && v <= 0xFAFF) {
                            return true
                        }
                    }
                    i &+= 3
                    continue
                }
                if i &+ 3 < n {
                    let v = (UInt32(b0 & 0x07) << 18) | (UInt32(buf[i &+ 1] & 0x3F) << 12) |
                        (UInt32(buf[i &+ 2] & 0x3F) << 6) | UInt32(buf[i &+ 3] & 0x3F)
                    if v >= 0x20000 && v <= 0x2FA1F {
                        return true
                    }
                }
                i &+= 4
            }
            return false
        }) {
            return result
        }
        for s in text.unicodeScalars {
            let v = s.value
            if (0x4E00...0x9FFF).contains(v) || (0x3400...0x4DBF).contains(v) ||
               (0xF900...0xFAFF).contains(v) || (0x20000...0x2FA1F).contains(v) {
                return true
            }
        }
        return false
    }

    private static func allowEnglishInChinese(_ word: String, keyLength: Int, hasChineseExact: Bool) -> Bool {
        if keyLength < 2 { return false }
        if keyLength == 2 { return chineseModeTwoLetterEnglish.contains(word) }
        if keyLength == 3 { return hasUpperASCII(word) || !hasChineseExact }
        return true
    }

    private static func isPinyinVowel(_ b: UInt8) -> Bool {
        b == 97 || b == 101 || b == 105 || b == 111 || b == 117 || b == 118
    }

    private static let fuzzyTotalProbeBudget = 24
    private static let repairViterbiBudget = 6
    private static let qwertyLenMin = 4
    private static let qwertyLenMax = 24
    private static let qwertyThreeLetterCap = 6
    private static let midInsertCapBroken = 12
    private static let midInsertCapValid = 8

    private struct FuzzyVariant {
        let key: String
        let penalty: Int
        let syllables: Int
    }

    private static func generateChineseFuzzyVariants(_ raw: String, phoneticOnly: Bool,
                                                     hasExactZhFull: Bool, maxCount: Int) -> [FuzzyVariant] {
        let bytes = Array(raw.utf8)
        let n = bytes.count
        guard (2...qwertyLenMax).contains(n), !bytes.contains(39) else { return [] }
        let inputMetrics = pinyinSegmentMetrics(bytes)
        let isBroken = inputMetrics.syllables < 0
        var out = [FuzzyVariant]()
        var seen: [String: Int] = [raw: 0]
        var indexByKey = [String: Int]()

        func add(_ arr: [UInt8], _ penalty: Int, requireValid: Bool = true) {
            guard !arr.isEmpty, arr.count <= 28 else { return }
            let syl = pinyinSyllableCount(arr)
            if requireValid && syl <= 0 { return }
            let s = String(decoding: arr, as: UTF8.self)
            if let prev = seen[s], prev <= penalty { return }
            if let idx = indexByKey[s] {
                seen[s] = penalty
                out[idx] = FuzzyVariant(key: s, penalty: penalty, syllables: syl)
                return
            }
            seen[s] = penalty
            indexByKey[s] = out.count
            out.append(FuzzyVariant(key: s, penalty: penalty, syllables: syl))
        }

        // 1. ü spelling compatibility (j/q/x/y + v -> u; l/n + ue/ve/u/v)
        if bytes.contains(118) { // 'v'
            var copy = bytes
            var changed = false
            for i in 1..<copy.count {
                let p = copy[i - 1]
                if copy[i] == 118 && (p == 106 || p == 113 || p == 120 || p == 121) { // j q x y
                    copy[i] = 117 // 'u'
                    changed = true
                }
            }
            if changed { add(copy, 160) }
        }
        for (from, to) in [("lue", "lve"), ("lve", "lue"), ("nue", "nve"), ("nve", "nue")] {
            if let r = raw.range(of: from) {
                var s = raw
                s.replaceSubrange(r, with: to)
                add(Array(s.utf8), 160)
            }
        }
        if n <= 4 {
            for (from, to) in [("lu", "lv"), ("lv", "lu"), ("nu", "nv"), ("nv", "nu")] {
                if let r = raw.range(of: from) {
                    var s = raw
                    s.replaceSubrange(r, with: to)
                    add(Array(s.utf8), 160)
                }
            }
        }

        // 2. Flat / retroflex initials (z<->zh, c<->ch, s<->sh)
        var sites = [(pos: Int, remove: Bool)]()
        for i in bytes.indices where sites.count < 2 {
            let c = bytes[i]
            guard c == 122 || c == 99 || c == 115 else { continue } // z c s
            if i > 0 {
                let p = bytes[i - 1]
                if !isPinyinVowel(p) && p != 110 && p != 103 { continue } // n g
            }
            if i + 1 < n && bytes[i + 1] == 104 { // 'h'
                sites.append((i, true))
            } else if i + 1 < n && isPinyinVowel(bytes[i + 1]) {
                sites.append((i, false))
            }
        }
        func applySite(_ arr: [UInt8], _ site: (pos: Int, remove: Bool)) -> [UInt8] {
            var copy = arr
            if site.remove {
                copy.remove(at: site.pos + 1)
            } else {
                copy.insert(104, at: site.pos + 1) // 'h'
            }
            return copy
        }
        for st in sites {
            add(applySite(bytes, st), 160)
        }
        if sites.count == 2 {
            add(applySite(applySite(bytes, sites[1]), sites[0]), 192)
        }

        // 3. Front / back nasals (an<->ang, en<->eng, in<->ing), merged ng+g (yingai->yinggai), in->ian
        if n >= 2 {
            for i in 0..<(n - 1) {
                let v = bytes[i]
                guard bytes[i + 1] == 110, v == 97 || v == 101 || v == 105 || v == 111 else { continue } // a e i o + n
                if i + 2 < n && bytes[i + 2] == 103 { // 'g'
                    if i + 3 < n {
                        let nxt = bytes[i + 3]
                        if nxt == 97 || nxt == 101 || nxt == 111 || nxt == 117 { // a e o u
                            var copy = bytes
                            copy.insert(103, at: i + 3)
                            add(copy, 160)
                        }
                    }
                    if v != 111 { // not 'o'
                        var copy = bytes
                        copy.remove(at: i + 2)
                        add(copy, 160)
                    }
                } else if i + 2 == n || !isPinyinVowel(bytes[i + 2]) {
                    if v != 111 {
                        var copy = bytes
                        copy.insert(103, at: i + 2)
                        add(copy, 160)
                        if v == 105 { // in -> ian
                            var ian = bytes
                            ian.insert(97, at: i + 1)
                            add(ian, 200)
                        }
                    }
                }
            }
        }

        // 4. n <-> l fuzzy initials (e.g. luli <-> nuli, li <-> ni, la <-> na), penalty 180
        var nlCount = 0
        for i in bytes.indices where nlCount < 2 {
            let c = bytes[i]
            guard c == 110 || c == 108 else { continue } // n l
            guard i + 1 < n && isPinyinVowel(bytes[i + 1]) else { continue }
            if i > 0 {
                let p = bytes[i - 1]
                if !isPinyinVowel(p) && p != 110 && p != 103 { continue }
            }
            nlCount += 1
            var copy = bytes
            copy[i] = (c == 110) ? 108 : 110
            add(copy, 180)
        }

        // 5. f <-> h fuzzy initials (e.g. fu <-> hu, fa <-> ha), penalty 200
        var fhCount = 0
        for i in bytes.indices where fhCount < 2 {
            let c = bytes[i]
            guard c == 102 || c == 104 else { continue } // f h
            guard i + 1 < n && isPinyinVowel(bytes[i + 1]) else { continue }
            if i > 0 {
                let p = bytes[i - 1]
                // Exclude digraphs zh/ch/sh; only treat h as an initial after syllable boundary.
                if !isPinyinVowel(p) && p != 110 && p != 103 { continue }
            }
            fhCount += 1
            var copy = bytes
            copy[i] = (c == 102) ? 104 : 102
            add(copy, 200)
        }

        if phoneticOnly || n < 4 {
            return Array(out.sorted { a, b in
                if a.penalty != b.penalty { return a.penalty < b.penalty }
                if a.syllables != b.syllables { return a.syllables < b.syllables }
                return a.key.utf8.lexicographicallyPrecedes(b.key.utf8)
            }.prefix(maxCount))
        }

        let lo = isBroken ? max(0, min(inputMetrics.fwdReach, inputMetrics.bwdReach) - 3) : 0
        let hi = isBroken ? min(n, max(inputMetrics.fwdReach, inputMetrics.bwdReach) + 3) : n

        // 6. Double-tap deduplication (niihao->nihao, wommen->women, nnihao->nihao)
        for i in 0..<(n - 1) where bytes[i] == bytes[i + 1] {
            var copy = bytes
            copy.remove(at: i)
            add(copy, 192)
        }

        // 7. Adjacent transposition (nhiao->nihao, womne->women, shenem->shenme, kyei->keyi)
        for i in 0..<(n - 1) where bytes[i] != bytes[i + 1] {
            var copy = bytes
            copy.swapAt(i, i + 1)
            add(copy, 224)
        }

        // 8. Word-level extra character deletion for unsegmentable input
        //    (e.g. nihaoi->nihao neighbor penalty 230, jintiant->jintian / nihaob->nihao dangling penalty 250)
        if isBroken {
            for i in lo..<hi {
                let adjNeighbor = (i > 0 && isQWERTYNeighbor(bytes[i], bytes[i - 1])) ||
                    (i + 1 < n && isQWERTYNeighbor(bytes[i], bytes[i + 1]))
                if adjNeighbor {
                    var copy = bytes
                    copy.remove(at: i)
                    add(copy, 230)
                } else if i >= inputMetrics.fwdReach || i < inputMetrics.bwdReach || i == n - 1 {
                    var copy = bytes
                    copy.remove(at: i)
                    add(copy, 250)
                }
            }
        }

        // 9. Missing vowel/nasal/h insertion (shnme->shenme, sheme->shenme, wanshag->wanshang, buhaoyis->buhaoyisi)
        let inserts: [UInt8] = [97, 101, 105, 111, 117, 110, 103, 104] // a e i o u n g h
        var insertCandidates = [FuzzyVariant]()
        var insertSeen = Set<String>([raw])
        if isBroken {
            for i in lo...hi {
                let penalty = (i == n) ? 256 : 240
                for ch in inserts {
                    var copy = bytes
                    copy.insert(ch, at: i)
                    let syl = pinyinSyllableCount(copy)
                    guard syl > 0 else { continue }
                    let s = String(decoding: copy, as: UTF8.self)
                    guard !seen.keys.contains(s), insertSeen.insert(s).inserted else { continue }
                    insertCandidates.append(FuzzyVariant(key: s, penalty: penalty, syllables: syl))
                }
            }
            insertCandidates.sort { a, b in
                if a.syllables != b.syllables { return a.syllables < b.syllables }
                if a.penalty != b.penalty { return a.penalty < b.penalty }
                return a.key.utf8.lexicographicallyPrecedes(b.key.utf8)
            }
            for v in insertCandidates.prefix(midInsertCapBroken) {
                add(Array(v.key.utf8), v.penalty)
            }
        } else if !hasExactZhFull && n <= 8 {
            // Segmentable yet no exact Chinese word (e.g. sheme->shenme, zenmeyan->zenmeyang):
            // only accept insertions that do not increase syllable count.
            for i in 0...n {
                let penalty = (i == n) ? 256 : 240
                for ch in inserts {
                    var copy = bytes
                    copy.insert(ch, at: i)
                    let syl = pinyinSyllableCount(copy)
                    guard syl > 0 && syl <= inputMetrics.syllables else { continue }
                    let s = String(decoding: copy, as: UTF8.self)
                    guard !seen.keys.contains(s), insertSeen.insert(s).inserted else { continue }
                    insertCandidates.append(FuzzyVariant(key: s, penalty: penalty, syllables: syl))
                }
            }
            insertCandidates.sort { a, b in
                if a.syllables != b.syllables { return a.syllables < b.syllables }
                if a.penalty != b.penalty { return a.penalty < b.penalty }
                return a.key.utf8.lexicographicallyPrecedes(b.key.utf8)
            }
            for v in insertCandidates.prefix(midInsertCapValid) {
                add(Array(v.key.utf8), v.penalty)
            }
        }

        return Array(out.sorted { a, b in
            if a.penalty != b.penalty { return a.penalty < b.penalty }
            if a.syllables != b.syllables { return a.syllables < b.syllables }
            return a.key.utf8.lexicographicallyPrecedes(b.key.utf8)
        }.prefix(maxCount))
    }

    private static func generateQWERTYNeighborVariants(_ raw: String, allowThreeLetter: Bool,
                                                       maxCount: Int, skip: Set<String>) -> [FuzzyVariant] {
        guard maxCount > 0 else { return [] }
        let bytes = Array(raw.utf8)
        let n = bytes.count
        guard !bytes.contains(39) else { return [] }
        let isThree = n == 3 && allowThreeLetter
        guard isThree || (qwertyLenMin...qwertyLenMax).contains(n) else { return [] }
        let cap = isThree ? min(qwertyThreeLetterCap, maxCount) : maxCount
        let metrics = pinyinSegmentMetrics(bytes)
        let lo = metrics.syllables < 0 ? max(0, min(metrics.fwdReach, metrics.bwdReach) - 3) : 0
        let hi = metrics.syllables < 0 ? min(n, max(metrics.fwdReach, metrics.bwdReach) + 3) : n
        guard lo < hi else { return [] }

        var out = [FuzzyVariant]()
        var seen: Set<String> = [raw]
        var copy = bytes
        for i in lo..<hi {
            guard let neighbors = qwertyNeighbors[bytes[i]] else { continue }
            let orig = copy[i]
            for nb in neighbors {
                copy[i] = nb
                let syl = pinyinSyllableCount(copy)
                guard syl > 0 else { continue }
                let s = String(decoding: copy, as: UTF8.self)
                guard !skip.contains(s), seen.insert(s).inserted else { continue }
                out.append(FuzzyVariant(key: s, penalty: 320, syllables: syl))
            }
            copy[i] = orig
        }
        out.sort { a, b in
            if a.syllables != b.syllables { return a.syllables < b.syllables }
            return a.key.utf8.lexicographicallyPrecedes(b.key.utf8)
        }
        return Array(out.prefix(cap))
    }

    private func fuzzyChinese(_ raw: String, previous: String, generation: Int,
                              phoneticOnly: Bool, hasExactZhFull: Bool,
                              allowThreeLetterNeighbor: Bool, minFreq: Int,
                              probeBudget: Int,
                              transitionCache: inout [String: [(Int, Int)]]) throws -> [(candidate: PinyinCandidate, score: Int, freq: Int)] {
        let prevTransitions: [(Int, Int)]
        if !previous.isEmpty, let base {
            if let cached = transitionCache[previous] {
                prevTransitions = cached
            } else if let word = try base.find(previous) {
                let succ = try base.successors(word.id)
                transitionCache[previous] = succ
                prevTransitions = succ
            } else {
                transitionCache[previous] = []
                prevTransitions = []
            }
        } else {
            prevTransitions = []
        }

        let budget = max(0, min(Self.fuzzyTotalProbeBudget, probeBudget))
        guard budget > 0 else { return [] }
        var probesUsed = 0
        var probedKeys = Set<String>()
        var hits = [String: (entry: Entry, score: Int, penalty: Int)]()
        var bestPhaseAFreq = 0
        var bestPhaseAPenalty = Int.max

        func probe(_ variants: [FuzzyVariant]) throws {
            for v in variants {
                guard probesUsed < budget else { break }
                if !probedKeys.insert(v.key).inserted { continue }
                probesUsed += 1
                try Task.checkCancellation()
                let regular = try base?.lookup(v.key, short: false, complete: false, limit: 3)
                let custom = try personal?.lookup(v.key, short: false, complete: false, limit: 3)
                var domainExact = [MPYFile.Word]()
                for pack in domains {
                    domainExact += try pack.lookup(v.key, short: false, complete: false, limit: 3).exact
                }
                let entries = try merge(regular?.exact ?? [], custom?.exact ?? [], domainWords: domainExact, short: false)
                for entry in entries.prefix(3) {
                    guard Self.containsHan(entry.text), entry.freq >= minFreq else { continue }
                    let weight = prevTransitions.first { $0.0 == entry.baseID }?.1 ?? 0
                    let s = entry.score + weight - v.penalty
                    if entry.freq > bestPhaseAFreq {
                        bestPhaseAFreq = entry.freq
                        bestPhaseAPenalty = v.penalty
                    } else if entry.freq == bestPhaseAFreq && v.penalty < bestPhaseAPenalty {
                        bestPhaseAPenalty = v.penalty
                    }
                    if let old = hits[entry.text], old.score >= s { continue }
                    hits[entry.text] = (entry, s, v.penalty)
                }
            }
        }

        let phaseAVariants = Self.generateChineseFuzzyVariants(raw, phoneticOnly: phoneticOnly,
                                                               hasExactZhFull: hasExactZhFull,
                                                               maxCount: budget)
        try probe(phaseAVariants)

        let hasStrongPhaseAHit = bestPhaseAFreq >= 50_000 && bestPhaseAPenalty <= 256
        let remaining = budget - probesUsed
        if !phoneticOnly && !hasStrongPhaseAHit && remaining > 0 {
            let qwertyVariants = Self.generateQWERTYNeighborVariants(
                raw,
                allowThreeLetter: allowThreeLetterNeighbor,
                maxCount: remaining,
                skip: probedKeys
            )
            try probe(qwertyVariants)
        }
        guard !hits.isEmpty else { return [] }
        return hits.values.sorted { a, b in
            if a.score != b.score { return a.score > b.score }
            if a.entry.freq != b.entry.freq { return a.entry.freq > b.entry.freq }
            return a.entry.text.utf8.lexicographicallyPrecedes(b.entry.text.utf8)
        }.prefix(5).map {
            (PinyinCandidate(text: $0.entry.text, consumed: raw.utf8.count, last: $0.entry.text, generation: generation), $0.score, $0.entry.freq)
        }
    }

    private static let validPinyinSyllables: Set<String> = [
        "a", "ai", "an", "ang", "ao",
        "ba", "bai", "ban", "bang", "bao", "bei", "ben", "beng", "bi", "bian", "biao", "bie", "bin", "bing", "bo", "bu",
        "ca", "cai", "can", "cang", "cao", "ce", "cei", "cen", "ceng", "cha", "chai", "chan", "chang", "chao", "che", "chen", "cheng", "chi", "chong", "chou", "chu", "chua", "chuai", "chuan", "chuang", "chui", "chun", "chuo", "ci", "cong", "cou", "cu", "cuan", "cui", "cun", "cuo",
        "da", "dai", "dan", "dang", "dao", "de", "dei", "den", "deng", "di", "dia", "dian", "diao", "die", "ding", "diu", "dong", "dou", "du", "duan", "dui", "dun", "duo",
        "e", "ei", "en", "eng", "er",
        "fa", "fan", "fang", "fei", "fen", "feng", "fiao", "fo", "fou", "fu",
        "ga", "gai", "gan", "gang", "gao", "ge", "gei", "gen", "geng", "gong", "gou", "gu", "gua", "guai", "guan", "guang", "gui", "gun", "guo",
        "ha", "hai", "han", "hang", "hao", "he", "hei", "hen", "heng", "hong", "hou", "hu", "hua", "huai", "huan", "huang", "hui", "hun", "huo",
        "ji", "jia", "jian", "jiang", "jiao", "jie", "jin", "jing", "jiong", "jiu", "ju", "juan", "jue", "jun",
        "ka", "kai", "kan", "kang", "kao", "ke", "kei", "ken", "keng", "kong", "kou", "ku", "kua", "kuai", "kuan", "kuang", "kui", "kun", "kuo",
        "la", "lai", "lan", "lang", "lao", "le", "lei", "leng", "li", "lia", "lian", "liang", "liao", "lie", "lin", "ling", "liu", "lo", "long", "lou", "lu", "luan", "lue", "lun", "luo", "lv", "lve",
        "ma", "mai", "man", "mang", "mao", "me", "mei", "men", "meng", "mi", "mian", "miao", "mie", "min", "ming", "miu", "mo", "mou", "mu",
        "na", "nai", "nan", "nang", "nao", "ne", "nei", "nen", "neng", "ni", "nian", "niang", "niao", "nie", "nin", "ning", "niu", "nong", "nou", "nu", "nuan", "nue", "nun", "nuo", "nv", "nve",
        "o", "ou",
        "pa", "pai", "pan", "pang", "pao", "pei", "pen", "peng", "pi", "pian", "piao", "pie", "pin", "ping", "po", "pou", "pu",
        "qi", "qia", "qian", "qiang", "qiao", "qie", "qin", "qing", "qiong", "qiu", "qu", "quan", "que", "qun",
        "ran", "rang", "rao", "re", "ren", "reng", "ri", "rong", "rou", "ru", "rua", "ruan", "rui", "run", "ruo",
        "sa", "sai", "san", "sang", "sao", "se", "sen", "seng", "sha", "shai", "shan", "shang", "shao", "she", "shei", "shen", "sheng", "shi", "shou", "shu", "shua", "shuai", "shuan", "shuang", "shui", "shun", "shuo", "si", "song", "sou", "su", "suan", "sui", "sun", "suo",
        "ta", "tai", "tan", "tang", "tao", "te", "tei", "teng", "ti", "tian", "tiao", "tie", "ting", "tong", "tou", "tu", "tuan", "tui", "tun", "tuo",
        "wa", "wai", "wan", "wang", "wei", "wen", "weng", "wo", "wu",
        "xi", "xia", "xian", "xiang", "xiao", "xie", "xin", "xing", "xiong", "xiu", "xu", "xuan", "xue", "xun",
        "ya", "yan", "yang", "yao", "ye", "yi", "yin", "ying", "yo", "yong", "you", "yu", "yuan", "yue", "yun",
        "za", "zai", "zan", "zang", "zao", "ze", "zei", "zen", "zeng", "zha", "zhai", "zhan", "zhang", "zhao", "zhe", "zhei", "zhen", "zheng", "zhi", "zhong", "zhou", "zhu", "zhua", "zhuai", "zhuan", "zhuang", "zhui", "zhun", "zhuo", "zi", "zong", "zou", "zu", "zuan", "zui", "zun", "zuo"
    ]

    private static let validPinyinPrefixes: Set<String> = {
        var out = Set<String>()
        out.reserveCapacity(256)
        for syl in validPinyinSyllables where syl.count > 1 {
            var end = syl.startIndex
            for _ in 1..<syl.count {
                end = syl.index(after: end)
                out.insert(String(syl[..<end]))
            }
        }
        return out
    }()

    static func formatPreedit(_ raw: String) -> String {
        guard raw.utf8.count > 1 else { return raw }
        let bytes = Array(raw.utf8)
        guard bytes.allSatisfy({ $0 == 39 || (97...122).contains($0) }) else { return raw }
        if !bytes.contains(39) {
            return formatPreeditChunk(raw)
        }
        return raw.split(separator: "'", omittingEmptySubsequences: false)
            .map { $0.isEmpty ? "" : formatPreeditChunk(String($0)) }
            .joined(separator: "'")
    }

    private static func formatPreeditChunk(_ chunk: String) -> String {
        let bytes = Array(chunk.utf8)
        let n = bytes.count
        guard n > 1 else { return chunk }
        let inf = 1 << 20
        var dpCost = [Int](repeating: inf, count: n + 1)
        var dpPrev = [Int](repeating: -1, count: n + 1)
        dpCost[0] = 0
        for i in 0..<n where dpCost[i] < inf {
            let maxL = min(6, n - i)
            let startsVowel = bytes[i] == 97 || bytes[i] == 101 || bytes[i] == 111 // a, e, o
            let onsetPenalty = (i > 0 && startsVowel) ? 5 : 0
            for l in 1...maxL {
                let seg = String(decoding: bytes[i..<(i + l)], as: UTF8.self)
                if validPinyinSyllables.contains(seg) {
                    let cost = dpCost[i] + 100 + onsetPenalty
                    if cost < dpCost[i + l] {
                        dpCost[i + l] = cost
                        dpPrev[i + l] = i
                    }
                }
            }
        }
        var bestCost = dpCost[n]
        var bestSplit = -1
        let minK = max(0, n - 5)
        for k in minK..<n where dpCost[k] < inf {
            let tailLen = n - k
            // Keep 1-letter vowel + 1..2 letter incomplete prefix unsplit (e.g. "ok", "at", "os", "ash").
            if k == 1 && tailLen <= 2 { continue }
            let tail = String(decoding: bytes[k..<n], as: UTF8.self)
            if validPinyinPrefixes.contains(tail) && !validPinyinSyllables.contains(tail) {
                let cost = dpCost[k] + 120
                if cost < bestCost {
                    bestCost = cost
                    bestSplit = k
                }
            }
        }
        guard bestCost < inf else { return chunk }
        var parts = [String]()
        var cur = bestSplit >= 0 ? bestSplit : n
        if bestSplit >= 0 {
            parts.append(String(decoding: bytes[bestSplit..<n], as: UTF8.self))
        }
        while cur > 0 {
            let prev = dpPrev[cur]
            guard prev >= 0 else { return chunk }
            parts.append(String(decoding: bytes[prev..<cur], as: UTF8.self))
            cur = prev
        }
        guard parts.count > 1 else { return chunk }
        parts.reverse()
        return parts.joined(separator: " ")
    }

    private struct PinyinSyllableTrie {
        // Flat 26-way ASCII trie: next[node * 26 + (byte - 97)] -> child node (0 = none).
        let next: [Int32]
        let isSyllable: [Bool]

        init(syllables: Set<String>) {
            var nextArr = [Int32](repeating: 0, count: 26)
            var isSyl = [false]
            for syl in syllables {
                var node = 0
                for b in syl.utf8 {
                    let c = Int(b) - 97
                    guard c >= 0 && c < 26 else { break }
                    let slot = node * 26 + c
                    var child = Int(nextArr[slot])
                    if child == 0 {
                        child = isSyl.count
                        nextArr[slot] = Int32(child)
                        nextArr.append(contentsOf: repeatElement(0, count: 26))
                        isSyl.append(false)
                    }
                    node = child
                }
                isSyl[node] = true
            }
            self.next = nextArr
            self.isSyllable = isSyl
        }
    }

    private static let syllableTrie = PinyinSyllableTrie(syllables: validPinyinSyllables)

    @inline(__always)
    private static func pinyinSyllableCount(_ bytes: [UInt8]) -> Int {
        let n = bytes.count
        guard n > 0 else { return 0 }
        let inf = 1 << 20
        var dp = [Int](repeating: inf, count: n + 1)
        dp[0] = 0
        let trieNext = syllableTrie.next
        let trieEnd = syllableTrie.isSyllable
        trieNext.withUnsafeBufferPointer { nextBuf in
            trieEnd.withUnsafeBufferPointer { endBuf in
                bytes.withUnsafeBufferPointer { bBuf in
                    for i in 0..<n {
                        let cur = dp[i]
                        guard cur < inf else { continue }
                        let maxL = min(6, n &- i)
                        var node = 0
                        let nextCost = cur &+ 1
                        for l in 1...maxL {
                            let b = bBuf[i &+ l &- 1]
                            guard b >= 97 && b <= 122 else { break }
                            let child = Int(nextBuf[node &* 26 &+ Int(b &- 97)])
                            if child == 0 { break }
                            node = child
                            if endBuf[node] && nextCost < dp[i &+ l] {
                                dp[i &+ l] = nextCost
                            }
                        }
                    }
                }
            }
        }
        return dp[n] < inf ? dp[n] : -1
    }

    private static func pinyinSegmentMetrics(_ bytes: [UInt8]) -> (syllables: Int, fwdReach: Int, bwdReach: Int) {
        let n = bytes.count
        guard n > 0 else { return (0, 0, 0) }
        let inf = 1 << 20
        var dp = [Int](repeating: inf, count: n + 1)
        dp[0] = 0
        var fwdReach = 0
        let trieNext = syllableTrie.next
        let trieEnd = syllableTrie.isSyllable
        trieNext.withUnsafeBufferPointer { nextBuf in
            trieEnd.withUnsafeBufferPointer { endBuf in
                bytes.withUnsafeBufferPointer { bBuf in
                    for i in 0..<n {
                        let cur = dp[i]
                        guard cur < inf else { continue }
                        if i > fwdReach { fwdReach = i }
                        let maxL = min(6, n &- i)
                        var node = 0
                        let nextCost = cur &+ 1
                        for l in 1...maxL {
                            let b = bBuf[i &+ l &- 1]
                            guard b >= 97 && b <= 122 else { break }
                            let child = Int(nextBuf[node &* 26 &+ Int(b &- 97)])
                            if child == 0 { break }
                            node = child
                            if endBuf[node] && nextCost < dp[i &+ l] {
                                dp[i &+ l] = nextCost
                            }
                        }
                    }
                }
            }
        }
        if dp[n] < inf {
            return (dp[n], n, 0)
        }
        for i in stride(from: n, through: 0, by: -1) where dp[i] < inf {
            fwdReach = i
            break
        }
        var bdp = [Bool](repeating: false, count: n + 1)
        bdp[n] = true
        var bwdReach = n
        trieNext.withUnsafeBufferPointer { nextBuf in
            trieEnd.withUnsafeBufferPointer { endBuf in
                bytes.withUnsafeBufferPointer { bBuf in
                    for i in stride(from: n - 1, through: 0, by: -1) {
                        let maxL = min(6, n &- i)
                        var node = 0
                        for l in 1...maxL {
                            let b = bBuf[i &+ l &- 1]
                            guard b >= 97 && b <= 122 else { break }
                            let child = Int(nextBuf[node &* 26 &+ Int(b &- 97)])
                            if child == 0 { break }
                            node = child
                            if endBuf[node] && bdp[i &+ l] {
                                bdp[i] = true
                                bwdReach = i
                                break
                            }
                        }
                    }
                }
            }
        }
        return (-1, fwdReach, bwdReach)
    }

    private static func isQWERTYNeighbor(_ a: UInt8, _ b: UInt8) -> Bool {
        qwertyNeighbors[a]?.contains(b) == true
    }

    private struct SentenceVariant {
        let key: String
        let penalty: Int
        let syllables: Int
        let phonetic: Bool
    }

    private static func generateSentencePhoneticVariants(_ bytes: [UInt8]) -> [SentenceVariant] {
        let n = bytes.count
        guard (4...32).contains(n) else { return [] }
        let raw = String(decoding: bytes, as: UTF8.self)
        var out = [SentenceVariant]()
        var seen: [String: Int] = [raw: 0]
        func add(_ arr: [UInt8], _ penalty: Int) {
            guard !arr.isEmpty, arr.count <= 36 else { return }
            let syl = pinyinSyllableCount(arr)
            guard syl > 0 else { return }
            let s = String(decoding: arr, as: UTF8.self)
            if let prev = seen[s], prev <= penalty { return }
            seen[s] = penalty
            out.append(SentenceVariant(key: s, penalty: penalty, syllables: syl, phonetic: true))
        }

        if bytes.contains(118) { // 'v'
            var copy = bytes
            var changed = false
            for i in 1..<copy.count {
                let p = copy[i - 1]
                if copy[i] == 118 && (p == 106 || p == 113 || p == 120 || p == 121) {
                    copy[i] = 117
                    changed = true
                }
            }
            if changed { add(copy, 160) }
        }

        for i in 0..<n {
            let c = bytes[i]
            guard c == 122 || c == 99 || c == 115 else { continue } // z c s
            if i > 0 {
                let p = bytes[i - 1]
                if !isPinyinVowel(p) && p != 110 && p != 103 { continue }
            }
            if i + 1 < n && bytes[i + 1] == 104 { // 'h'
                var copy = bytes
                copy.remove(at: i + 1)
                add(copy, 160)
            } else if i + 1 < n && isPinyinVowel(bytes[i + 1]) {
                var copy = bytes
                copy.insert(104, at: i + 1)
                add(copy, 160)
            }
        }

        if n >= 2 {
            for i in 0..<(n - 1) {
                let v = bytes[i]
                guard bytes[i + 1] == 110, v == 97 || v == 101 || v == 105 || v == 111 else { continue }
                if i + 2 < n && bytes[i + 2] == 103 {
                    if i + 3 < n {
                        let nxt = bytes[i + 3]
                        if nxt == 97 || nxt == 101 || nxt == 111 || nxt == 117 {
                            var copy = bytes
                            copy.insert(103, at: i + 3)
                            add(copy, 160)
                        }
                    }
                    if v != 111 {
                        var copy = bytes
                        copy.remove(at: i + 2)
                        add(copy, 160)
                    }
                } else if i + 2 == n || !isPinyinVowel(bytes[i + 2]) {
                    if v != 111 {
                        var copy = bytes
                        copy.insert(103, at: i + 2)
                        add(copy, 160)
                        if v == 105 {
                            var ian = bytes
                            ian.insert(97, at: i + 1)
                            add(ian, 192)
                        }
                    }
                }
            }
        }
        return out
    }

    private static func generateWindowTypoVariants(_ bytes: [UInt8], lo rawLo: Int, hi rawHi: Int, maxSyllables: Int) -> [SentenceVariant] {
        let n = bytes.count
        guard (4...32).contains(n) else { return [] }
        let lo = max(0, rawLo)
        let hi = min(n, rawHi)
        guard lo < hi else { return [] }
        let raw = String(decoding: bytes, as: UTF8.self)
        var out = [SentenceVariant]()
        var seen: [String: Int] = [raw: 0]
        func add(_ arr: [UInt8], _ penalty: Int) {
            guard !arr.isEmpty, arr.count <= 36 else { return }
            let syl = pinyinSyllableCount(arr)
            guard syl > 0 else { return }
            if maxSyllables > 0 && syl > maxSyllables { return }
            let s = String(decoding: arr, as: UTF8.self)
            if let prev = seen[s], prev <= penalty { return }
            seen[s] = penalty
            out.append(SentenceVariant(key: s, penalty: penalty, syllables: syl, phonetic: false))
        }

        // 1. Double-tap dedup
        for i in lo..<hi where i + 1 < n && bytes[i] == bytes[i + 1] {
            var copy = bytes
            copy.remove(at: i)
            add(copy, 192)
        }
        // 2. Adjacent transposition
        for i in lo..<hi where i + 1 < n && bytes[i] != bytes[i + 1] {
            var copy = bytes
            copy.swapAt(i, i + 1)
            add(copy, 224)
        }
        // 3. Fat-finger extra neighbor deletion
        for i in lo..<hi {
            let dupOrNbr = (i > 0 && (bytes[i] == bytes[i - 1] || isQWERTYNeighbor(bytes[i], bytes[i - 1]))) ||
                (i + 1 < n && (bytes[i] == bytes[i + 1] || isQWERTYNeighbor(bytes[i], bytes[i + 1])))
            if dupOrNbr {
                var copy = bytes
                copy.remove(at: i)
                add(copy, 240)
            }
        }
        // 4. Missing vowel/nasal/h insertion (only for unsegmentable input)
        if maxSyllables == 0 {
            let inserts: [UInt8] = [97, 101, 105, 111, 117, 110, 103, 104] // a e i o u n g h
            for i in lo...hi {
                for ch in inserts {
                    var copy = bytes
                    copy.insert(ch, at: i)
                    add(copy, 256)
                }
            }
        }
        // 5. QWERTY neighbor substitution
        for i in lo..<hi {
            guard let neighbors = qwertyNeighbors[bytes[i]] else { continue }
            for nb in neighbors {
                var copy = bytes
                copy[i] = nb
                add(copy, 300)
            }
        }
        return out
    }

    @inline(__always)
    private func lmWordIDInt32(_ text: String, cache: inout [String: Int32]) -> Int32 {
        guard let lm, !text.isEmpty else { return -1 }
        if let hit = cache[text] {
            return hit
        }
        if let id = lm.wordID(text) {
            let v = Int32(id)
            cache[text] = v
            return v
        }
        cache[text] = -1
        return -1
    }

    @inline(__always)
    private func lmScore2QFast(
        _ lm: LanguageModelPack,
        w1: UInt32,
        range: LanguageModelPack.BigramRange,
        w2: UInt32,
        uniProb2: Int32,
        cache: inout [UInt64: Int32]
    ) -> Int32 {
        let span = range.hi &- range.lo
        if span == 0 {
            return range.boQ &+ uniProb2
        }
        if span <= 8 {
            return lm.score2Q(range: range, w2: w2, uniProb2: uniProb2)
        }
        let key = (UInt64(w1) << 32) | UInt64(w2)
        if let hit = cache[key] { return hit }
        let val = lm.score2Q(range: range, w2: w2, uniProb2: uniProb2)
        cache[key] = val
        return val
    }

    @inline(__always)
    private func lmTrigramParentCached(
        _ lm: LanguageModelPack,
        w1: UInt32,
        w2: UInt32,
        cache: inout [UInt64: LanguageModelPack.TrigramParent]
    ) -> LanguageModelPack.TrigramParent {
        let key = (UInt64(w1) << 32) | UInt64(w2)
        if let hit = cache[key] { return hit }
        let val = lm.trigramParent(w1, w2)
        cache[key] = val
        return val
    }

    @inline(__always)
    private func baseSuccessors(
        for path: Path,
        byID: inout [Int32: [(Int, Int)]],
        byText: inout [String: [(Int, Int)]]
    ) throws -> [(Int, Int)] {
        guard let base, !path.last.isEmpty else { return [] }
        let bid = path.baseID
        if bid >= 0 {
            if let cached = byID[bid] { return cached }
            let succ = try base.successors(Int(bid))
            byID[bid] = succ
            return succ
        }
        if bid == -1 {
            return []
        }
        if let cached = byText[path.last] { return cached }
        let succ: [(Int, Int)]
        if let word = try base.find(path.last) {
            succ = try base.successors(word.id)
            byID[Int32(word.id)] = succ
        } else {
            succ = []
        }
        byText[path.last] = succ
        return succ
    }

    @inline(__always)
    private static func edgeWeight(_ transitions: [(Int, Int)], baseID: Int?) -> Int {
        guard let bid = baseID, !transitions.isEmpty else { return 0 }
        for pair in transitions where pair.0 == bid {
            return pair.1
        }
        return 0
    }

    private func viterbiChineseOnly(_ raw: String, previous: String,
                                    prevBaseID: Int32, prevLMID: Int32,
                                    transitionCacheByID: inout [Int32: [(Int, Int)]],
                                    transitionCacheByText: inout [String: [(Int, Int)]],
                                    lmIDCache: inout [String: Int32],
                                    lm2Cache: inout [UInt64: Int32],
                                    tgParentCache: inout [UInt64: LanguageModelPack.TrigramParent],
                                    segCache: inout [String: (hasPrefix: Bool, entries: [Entry])]) throws -> Path? {
        let keys = Array(raw.utf8)
        let n = keys.count
        guard (1...40).contains(n) else { return nil }
        var paths = [[Path]](repeating: [], count: n + 1)
        paths[0] = [Path(previous, baseID: prevBaseID, lmID: prevLMID)]
        let activeLM = lm
        let emptyRange = LanguageModelPack.BigramRange(lo: 0, hi: 0, boQ: 0, valid: false)
        let emptyParent = LanguageModelPack.TrigramParent(tLo: 0, tHi: 0, boQ: 0, valid: false)

        func retain(_ path: Path, at end: Int) {
            if let idx = paths[end].firstIndex(where: { $0.hasSameLast(path) }) {
                guard path.better(paths[end][idx]) else { return }
                paths[end].remove(at: idx)
            }
            let idx = paths[end].firstIndex { path.better($0) } ?? paths[end].count
            if idx < 4 {
                paths[end].insert(path, at: idx)
                if paths[end].count > 4 { paths[end].removeLast() }
            }
        }
        for start in 0..<n where !paths[start].isEmpty {
            try Task.checkCancellation()
            let beam = paths[start]
            let beamCount = beam.count
            var transitions = [[(Int, Int)]]()
            transitions.reserveCapacity(beamCount)
            var pathBgRanges = [LanguageModelPack.BigramRange]()
            var pathTgParents = [LanguageModelPack.TrigramParent]()
            if let activeLM {
                pathBgRanges.reserveCapacity(beamCount)
                pathTgParents.reserveCapacity(beamCount)
                for path in beam {
                    transitions.append(try baseSuccessors(for: path, byID: &transitionCacheByID, byText: &transitionCacheByText))
                    if path.lmID >= 0 {
                        let w1 = UInt32(path.lmID)
                        pathBgRanges.append(activeLM.bigramRange(w1))
                        if path.count >= 1, let prev2 = path.previous, prev2.lmID >= 0 {
                            pathTgParents.append(lmTrigramParentCached(activeLM, w1: UInt32(prev2.lmID), w2: w1, cache: &tgParentCache))
                        } else {
                            pathTgParents.append(emptyParent)
                        }
                    } else {
                        pathBgRanges.append(emptyRange)
                        pathTgParents.append(emptyParent)
                    }
                }
            } else {
                for path in beam {
                    transitions.append(try baseSuccessors(for: path, byID: &transitionCacheByID, byText: &transitionCacheByText))
                }
            }
            for end in (start + 1)...n {
                let key = String(decoding: keys[start..<end], as: UTF8.self)
                let segMatched: Bool
                let topEntries: [Entry]
                if let cached = segCache[key] {
                    segMatched = cached.hasPrefix
                    topEntries = cached.entries
                } else {
                    let regular = try base?.lookup(key, short: false, complete: false, limit: 6)
                    let custom = try personal?.lookup(key, short: false, complete: false, limit: 6)
                    var domainExact = [MPYFile.Word]()
                    var domainMatched = false
                    for pack in domains {
                        let d = try pack.lookup(key, short: false, complete: false, limit: 6)
                        if d.hasPrefix { domainMatched = true }
                        if !d.exact.isEmpty { domainExact += d.exact }
                    }
                    segMatched = regular?.hasPrefix == true || custom?.hasPrefix == true || domainMatched
                    if segMatched {
                        let merged = try merge(regular?.exact ?? [], custom?.exact ?? [], domainWords: domainExact, short: false)
                        var filtered = [Entry]()
                        filtered.reserveCapacity(min(6, merged.count))
                        for e in merged where Self.containsHan(e.text) {
                            filtered.append(e)
                            if filtered.count == 6 { break }
                        }
                        topEntries = filtered
                    } else {
                        topEntries = []
                    }
                    segCache[key] = (segMatched, topEntries)
                }
                if !segMatched { break }
                for entry in topEntries {
                    let entryBaseID = entry.baseID.map(Int32.init) ?? -1
                    let entryScore = entry.score
                    let curLMID: Int32
                    let curUniProb: Int32
                    if let activeLM {
                        curLMID = lmWordIDInt32(entry.text, cache: &lmIDCache)
                        curUniProb = curLMID >= 0 ? Int32(activeLM.unigramProbQ(UInt32(curLMID))) : 0
                    } else {
                        curLMID = -1
                        curUniProb = 0
                    }
                    for i in 0..<beamCount {
                        let path = beam[i]
                        let baseEdge = Self.edgeWeight(transitions[i], baseID: entry.baseID)
                        let weight: Int
                        let w3Delta: Int
                        if let activeLM, curLMID >= 0, path.lmID >= 0 {
                            let w2 = UInt32(curLMID)
                            let s2 = lmScore2QFast(activeLM, w1: UInt32(path.lmID), range: pathBgRanges[i], w2: w2, uniProb2: curUniProb, cache: &lm2Cache)
                            let lmW2 = LanguageModelPack.transitionBoostForScore2Q(s2)
                            weight = baseEdge >= lmW2 ? baseEdge : lmW2
                            let parent = pathTgParents[i]
                            w3Delta = parent.valid ? activeLM.trigramDelta(parent: parent, w3: w2, s2: s2) : 0
                        } else {
                            weight = baseEdge
                            w3Delta = 0
                        }
                        let splitPenalty = path.count > 0 ? 768 : 0
                        let score = path.score + entryScore + weight + w3Delta - splitPenalty
                        if paths[end].count == 4 {
                            let worst = paths[end][3]
                            if score < worst.score || (score == worst.score && path.count + 1 > worst.count) {
                                continue
                            }
                        }
                        retain(Path(entry.text, score: score, previous: path, keyStart: start, keyEnd: end,
                                    baseID: entryBaseID, lmID: curLMID), at: end)
                    }
                }
            }
        }
        return paths[n].first.flatMap { $0.count > 0 ? $0 : nil }
    }

    private func repairSentence(_ raw: String, previous: String, prevBaseID: Int32, prevLMID: Int32,
                                generation: Int, bestPath: Path?, hasPrefixCompletions: Bool,
                                transitionCacheByID: inout [Int32: [(Int, Int)]],
                                transitionCacheByText: inout [String: [(Int, Int)]],
                                lmIDCache: inout [String: Int32],
                                lm2Cache: inout [UInt64: Int32],
                                tgParentCache: inout [UInt64: LanguageModelPack.TrigramParent],
                                segCache: inout [String: (hasPrefix: Bool, entries: [Entry])]) throws -> [(candidate: PinyinCandidate, score: Int, count: Int)] {
        let bytes = Array(raw.utf8)
        let n = bytes.count
        guard (4...32).contains(n), !bytes.contains(39) else { return [] }
        if hasPrefixCompletions, let bestPath, !bestPath.hasMidShort {
            return []
        }
        let metrics = Self.pinyinSegmentMetrics(bytes)
        let broken = bestPath == nil || bestPath?.hasMidShort == true || metrics.syllables < 0

        var variants = [SentenceVariant]()
        if broken {
            var lo = max(0, min(metrics.fwdReach, metrics.bwdReach) - 3)
            var hi = min(n, max(metrics.fwdReach, metrics.bwdReach) + 3)
            if let bestPath, bestPath.hasMidShort {
                var cur: Path? = bestPath
                while let node = cur, node.count > 0 {
                    if node.midShort {
                        lo = min(lo, max(0, node.keyStart - 3))
                        hi = max(hi, min(n, node.keyEnd + 3))
                    }
                    cur = node.previous
                }
            }
            variants += Self.generateSentencePhoneticVariants(bytes)
            variants += Self.generateWindowTypoVariants(bytes, lo: lo, hi: hi, maxSyllables: 0)
            if variants.isEmpty && n >= 8 {
                var bestSeed = [UInt8]()
                var bestSeedReach = metrics.fwdReach
                var bestSeedPenalty = 0
                func trySeed(_ arr: [UInt8], _ pen: Int) {
                    let r = Self.pinyinSegmentMetrics(arr).fwdReach
                    if r > bestSeedReach {
                        bestSeedReach = r
                        bestSeed = arr
                        bestSeedPenalty = pen
                    }
                }
                for i in lo..<hi where i + 1 < n {
                    var copy = bytes
                    if bytes[i] == bytes[i + 1] {
                        copy.remove(at: i)
                        trySeed(copy, 192)
                    } else {
                        copy.swapAt(i, i + 1)
                        trySeed(copy, 224)
                    }
                }
                for i in lo..<hi {
                    if let neighbors = Self.qwertyNeighbors[bytes[i]] {
                        for nb in neighbors {
                            var copy = bytes
                            copy[i] = nb
                            trySeed(copy, 300)
                        }
                    }
                }
                if !bestSeed.isEmpty {
                    let m2 = Self.pinyinSegmentMetrics(bestSeed)
                    let lo2 = max(0, min(m2.fwdReach, m2.bwdReach) - 3)
                    let hi2 = min(bestSeed.count, max(m2.fwdReach, m2.bwdReach) + 3)
                    for v in Self.generateSentencePhoneticVariants(bestSeed) {
                        variants.append(SentenceVariant(key: v.key, penalty: v.penalty + bestSeedPenalty, syllables: v.syllables, phonetic: true))
                    }
                    for v in Self.generateWindowTypoVariants(bestSeed, lo: lo2, hi: hi2, maxSyllables: 0) {
                        variants.append(SentenceVariant(key: v.key, penalty: v.penalty + bestSeedPenalty, syllables: v.syllables, phonetic: false))
                    }
                }
            }
        } else if let bestPath, bestPath.count >= 2 {
            variants += Self.generateSentencePhoneticVariants(bytes)
            var weakLo = n
            var weakHi = 0
            var cur: Path? = bestPath
            while let node = cur, node.count > 0 {
                if node.last.count == 1 {
                    weakLo = min(weakLo, node.keyStart)
                    weakHi = max(weakHi, node.keyEnd)
                }
                cur = node.previous
            }
            if weakLo < weakHi && (weakHi - weakLo) <= 10 {
                variants += Self.generateWindowTypoVariants(bytes, lo: max(0, weakLo - 2), hi: min(n, weakHi + 2), maxSyllables: metrics.syllables)
            }
        }

        guard !variants.isEmpty else { return [] }
        var bestByKey = [String: SentenceVariant]()
        for v in variants {
            if let old = bestByKey[v.key], old.penalty <= v.penalty { continue }
            bestByKey[v.key] = v
        }
        let pass1Budget = (broken && n >= 10) ? max(1, Self.repairViterbiBudget - 2) : Self.repairViterbiBudget
        let unique = bestByKey.values.sorted { a, b in
            let ra = a.penalty + a.syllables * 96
            let rb = b.penalty + b.syllables * 96
            if ra != rb { return ra < rb }
            if a.penalty != b.penalty { return a.penalty < b.penalty }
            return a.key.utf8.lexicographicallyPrecedes(b.key.utf8)
        }.prefix(pass1Budget)

        var resultsByText = [String: (candidate: PinyinCandidate, score: Int, count: Int)]()
        var bestBrokenKey = ""
        var bestBrokenPenalty = 0
        var bestBrokenPath: Path?
        var viterbiUsed = 0

        for v in unique {
            guard viterbiUsed < Self.repairViterbiBudget else { break }
            viterbiUsed += 1
            guard let p = try viterbiChineseOnly(
                v.key, previous: previous, prevBaseID: prevBaseID, prevLMID: prevLMID,
                transitionCacheByID: &transitionCacheByID, transitionCacheByText: &transitionCacheByText,
                lmIDCache: &lmIDCache, lm2Cache: &lm2Cache, tgParentCache: &tgParentCache, segCache: &segCache
            ), p.count > 0 else { continue }
            let text = p.text
            guard Self.containsHan(text), text.count >= 2 else { continue }
            let adjScore = p.score - v.penalty
            if broken && (bestBrokenPath == nil || adjScore > (bestBrokenPath!.score - bestBrokenPenalty)) {
                bestBrokenKey = v.key
                bestBrokenPenalty = v.penalty
                bestBrokenPath = p
            }
            if let bestPath, !bestPath.hasMidShort, metrics.syllables > 0 {
                if p.count < bestPath.count {
                    if adjScore <= bestPath.score { continue }
                } else if v.phonetic {
                    if adjScore <= bestPath.score + 128 { continue }
                } else {
                    continue
                }
            }
            let cand = PinyinCandidate(text: text, consumed: n, last: p.last, generation: generation)
            if let old = resultsByText[text], old.score >= adjScore { continue }
            resultsByText[text] = (cand, adjScore, p.count)
        }

        if broken, viterbiUsed < Self.repairViterbiBudget, let bPath = bestBrokenPath, bPath.count >= 3 {
            let phon = Self.generateSentencePhoneticVariants(Array(bestBrokenKey.utf8)).prefix(Self.repairViterbiBudget - viterbiUsed)
            for pv in phon {
                guard viterbiUsed < Self.repairViterbiBudget else { break }
                viterbiUsed += 1
                guard let p = try viterbiChineseOnly(
                    pv.key, previous: previous, prevBaseID: prevBaseID, prevLMID: prevLMID,
                    transitionCacheByID: &transitionCacheByID, transitionCacheByText: &transitionCacheByText,
                    lmIDCache: &lmIDCache, lm2Cache: &lm2Cache, tgParentCache: &tgParentCache, segCache: &segCache
                ), p.count > 0, p.count < bPath.count else { continue }
                let text = p.text
                guard Self.containsHan(text), text.count >= 2 else { continue }
                let adjScore = p.score - (bestBrokenPenalty + pv.penalty)
                if adjScore <= bPath.score - bestBrokenPenalty { continue }
                let cand = PinyinCandidate(text: text, consumed: n, last: p.last, generation: generation)
                if let old = resultsByText[text], old.score >= adjScore { continue }
                resultsByText[text] = (cand, adjScore, p.count)
            }
        }

        return resultsByText.values.sorted { a, b in
            if a.score != b.score { return a.score > b.score }
            if a.count != b.count { return a.count < b.count }
            return a.candidate.text.utf8.lexicographicallyPrecedes(b.candidate.text.utf8)
        }.prefix(3).map { $0 }
    }

    private static func englishScore(_ word: MPYFile.Word) -> Int {
        let baseScore = 64 * (Int.bitWidth - 1 - max(1, word.freq).leadingZeroBitCount) - 1152
        return baseScore + (hasUpperASCII(word.text) ? 64 : -192)
    }

    func clearCache() {
        sessionCache.store(nil)
    }

    func decode(_ raw: String, previous: String = "", generation: Int = 0, limit: Int = 32) throws -> [PinyinCandidate] {
        let keys = Array(raw.utf8)
        guard !keys.isEmpty else {
            sessionCache.store(nil)
            return []
        }
        guard keys.count <= 64, keys.allSatisfy({ $0 == 39 || (97...122).contains($0) }) else {
            sessionCache.store(nil)
            return []
        }
        let topLimit = max(16, limit)
        let cached = sessionCache.load(raw: keys, previous: previous, topLimit: topLimit)
        if let exact = cached.exact {
            return exact.map { PinyinCandidate(text: $0.text, consumed: $0.consumed, last: $0.last, generation: generation) }
        }
        let reusableSnap = cached.prefix
        let reusableEnd = reusableSnap?.raw.count ?? 0

        let activeLM = lm
        var transitionCacheByID = [Int32: [(Int, Int)]]()
        var transitionCacheByText = [String: [(Int, Int)]]()
        var lmIDCache = [String: Int32]()
        var lm2Cache = [UInt64: Int32]()
        var tgParentCache = [UInt64: LanguageModelPack.TrigramParent]()
        if activeLM != nil {
            lmIDCache.reserveCapacity(128)
            lm2Cache.reserveCapacity(256)
            tgParentCache.reserveCapacity(128)
        }
        var viterbiSegCache = [String: (hasPrefix: Bool, entries: [Entry])]()

        let prevBaseID: Int32
        let prevLMID: Int32
        if previous.isEmpty {
            prevBaseID = -1
            prevLMID = -1
        } else {
            if let snapRoot = reusableSnap?.paths.first?.first {
                prevBaseID = snapRoot.baseID
                prevLMID = snapRoot.lmID
            } else {
                prevBaseID = (try base?.find(previous)?.id).map(Int32.init) ?? -1
                prevLMID = lmWordIDInt32(previous, cache: &lmIDCache)
            }
        }

        var paths = [[Path]](repeating: [], count: keys.count + 1)
        var longestPrefix = [PinyinCandidate]()
        var firstSyllableChars = [PinyinCandidate]()
        if let snap = reusableSnap {
            for i in 0..<reusableEnd {
                paths[i] = snap.paths[i]
            }
            longestPrefix = snap.bestPrefix.map { PinyinCandidate(text: $0.text, consumed: $0.consumed, last: $0.last, generation: generation) }
            firstSyllableChars = snap.firstSyllableChars.map { PinyinCandidate(text: $0.text, consumed: $0.consumed, last: $0.last, generation: generation) }
        } else {
            paths[0] = [Path(previous, baseID: prevBaseID, lmID: prevLMID)]
        }

        var zhAliveAt = [Bool](repeating: true, count: keys.count)
        var enAliveAt = [Bool](repeating: english != nil, count: keys.count)
        var whole = [PinyinCandidate](), pinned = [PinyinCandidate]()
        var wholeExactCount = 0
        var hasExactZhFull = false
        var topExactZhFreq = 0
        var topCompletionFreq = 0
        var englishExact = [PinyinCandidate](), englishCompletions = [PinyinCandidate]()
        var hasExactBrandedEn = false

        let hasLM = activeLM != nil
        let beamLimit = hasLM ? 10 : 8
        let emptyRange = LanguageModelPack.BigramRange(lo: 0, hi: 0, boQ: 0, valid: false)
        let emptyParent = LanguageModelPack.TrigramParent(tLo: 0, tHi: 0, boQ: 0, valid: false)

        func candidate(_ text: String, _ count: Int, _ last: String) -> PinyinCandidate {
            PinyinCandidate(text: text, consumed: count, last: last, generation: generation)
        }
        func retain(_ path: Path, at end: Int) {
            if hasLM {
                var exactIdx = -1
                var sameLastCount = 0
                var worstSameLastIdx = -1
                let count = paths[end].count
                for idx in 0..<count {
                    let existing = paths[end][idx]
                    if existing.hasSameLast(path) {
                        if Path.samePrevLast(existing.previous, path.previous) {
                            exactIdx = idx
                            break
                        }
                        sameLastCount &+= 1
                        worstSameLastIdx = idx
                    }
                }
                if exactIdx >= 0 {
                    guard path.better(paths[end][exactIdx]) else { return }
                    paths[end].remove(at: exactIdx)
                } else if sameLastCount >= 2 && worstSameLastIdx >= 0 {
                    guard path.better(paths[end][worstSameLastIdx]) else { return }
                    paths[end].remove(at: worstSameLastIdx)
                }
                let index = paths[end].firstIndex { path.better($0) } ?? paths[end].count
                if index < 10 {
                    paths[end].insert(path, at: index)
                    if paths[end].count > 10 { paths[end].removeLast() }
                }
            } else {
                if let index = paths[end].firstIndex(where: { $0.hasSameLast(path) }) {
                    guard path.better(paths[end][index]) else { return }
                    paths[end].remove(at: index)
                }
                let index = paths[end].firstIndex { path.better($0) } ?? paths[end].count
                if index < 8 {
                    paths[end].insert(path, at: index)
                    if paths[end].count > 8 { paths[end].removeLast() }
                }
            }
        }
        for start in keys.indices where !paths[start].isEmpty {
            try Task.checkCancellation()
            if keys[start] == 39 {
                for path in paths[start] { retain(path, at: start + 1) }
                continue
            }
            let startEnd: Int
            var zhMatchedPrefix: Bool
            var enMatchedPrefix: Bool
            if start < reusableEnd, let snap = reusableSnap {
                startEnd = max(start + 1, reusableEnd)
                if start + 1 < reusableEnd {
                    zhMatchedPrefix = snap.zhAliveAt[start]
                    enMatchedPrefix = snap.enAliveAt[start]
                } else {
                    zhMatchedPrefix = true
                    enMatchedPrefix = english != nil
                }
            } else {
                startEnd = start + 1
                zhMatchedPrefix = true
                enMatchedPrefix = english != nil
            }
            if !zhMatchedPrefix && !enMatchedPrefix {
                zhAliveAt[start] = false
                enAliveAt[start] = false
                continue
            }
            let beam = paths[start]
            let beamCount = beam.count
            let initial = beam[0].count == 0
            var transitions = [[(Int, Int)]]()
            transitions.reserveCapacity(beamCount)
            var pathBgRanges = [LanguageModelPack.BigramRange]()
            var pathTgParents = [LanguageModelPack.TrigramParent]()
            if let activeLM {
                pathBgRanges.reserveCapacity(beamCount)
                pathTgParents.reserveCapacity(beamCount)
                for path in beam {
                    transitions.append(try baseSuccessors(for: path, byID: &transitionCacheByID, byText: &transitionCacheByText))
                    if path.lmID >= 0 {
                        let w1 = UInt32(path.lmID)
                        pathBgRanges.append(activeLM.bigramRange(w1))
                        if path.count >= 1, let prev2 = path.previous, prev2.lmID >= 0 {
                            pathTgParents.append(lmTrigramParentCached(activeLM, w1: UInt32(prev2.lmID), w2: w1, cache: &tgParentCache))
                        } else {
                            pathTgParents.append(emptyParent)
                        }
                    } else {
                        pathBgRanges.append(emptyRange)
                        pathTgParents.append(emptyParent)
                    }
                }
            } else {
                for path in beam {
                    transitions.append(try baseSuccessors(for: path, byID: &transitionCacheByID, byText: &transitionCacheByText))
                }
            }
            for end in startEnd...keys.count {
                if keys[end - 1] == 39 { break }
                let key = String(decoding: keys[start..<end], as: UTF8.self)
                let complete = initial && end == keys.count
                var exact = [Entry](), completions = [Entry]()
                var exactWords = Set<String>()
                var matched = false
                var segHasZhFullExact = false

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
                        let thisMatched = regular?.hasPrefix == true || custom?.hasPrefix == true || domainMatched
                        matched = matched || thisMatched
                        let rawEntries = try merge(regular?.exact ?? [], custom?.exact ?? [], domainWords: domainExact, short: short)
                        if !short && personal == nil && domains.isEmpty {
                            // Seed viterbiSegCache when regular.exact prefix(6) matches limit: 6 exactly.
                            if thisMatched {
                                var filtered = [Entry]()
                                let cap = min(6, rawEntries.count)
                                filtered.reserveCapacity(cap)
                                for idx in 0..<cap {
                                    let e = rawEntries[idx]
                                    if Self.containsHan(e.text) {
                                        filtered.append(e)
                                    }
                                }
                                viterbiSegCache[key] = (true, filtered)
                            } else {
                                viterbiSegCache[key] = (false, [])
                            }
                        }
                        let entries: [Entry]
                        if !short {
                            entries = rawEntries
                            for entry in rawEntries {
                                exactWords.insert(entry.text)
                            }
                        } else {
                            entries = rawEntries.filter { entry in
                                if !Self.containsHan(entry.text) { return false }
                                if !complete && Self.hasASCIILetter(entry.text) { return false }
                                return exactWords.insert(entry.text).inserted
                            }
                        }
                        if !short && entries.contains(where: { Self.containsHan($0.text) }) {
                            segHasZhFullExact = true
                        }
                        if initial {
                            exact += entries.prefix(fetchLimit)
                        }
                        if complete {
                            completions += try merge(regular?.completions ?? [], custom?.completions ?? [], domainWords: domainComp, short: false)
                        }
                        let isOneLetterMidShort = short && end - start == 1 && end < keys.count
                        let isMidShort = short && end < keys.count
                        let midShortPenalty = isOneLetterMidShort ? 576 : 0
                        for entry in entries.prefix(16) {
                            let entryBaseID = entry.baseID.map(Int32.init) ?? -1
                            let entryBaseScore = entry.score - midShortPenalty
                            let curLMID: Int32
                            let curUniProb: Int32
                            if let activeLM {
                                curLMID = lmWordIDInt32(entry.text, cache: &lmIDCache)
                                curUniProb = curLMID >= 0 ? Int32(activeLM.unigramProbQ(UInt32(curLMID))) : 0
                            } else {
                                curLMID = -1
                                curUniProb = 0
                            }
                            for i in 0..<beamCount {
                                let path = beam[i]
                                let baseEdge = Self.edgeWeight(transitions[i], baseID: entry.baseID)
                                let weight: Int
                                let w3Delta: Int
                                if let activeLM, curLMID >= 0, path.lmID >= 0 {
                                    let w2 = UInt32(curLMID)
                                    let s2 = lmScore2QFast(activeLM, w1: UInt32(path.lmID), range: pathBgRanges[i], w2: w2, uniProb2: curUniProb, cache: &lm2Cache)
                                    let lmW2 = LanguageModelPack.transitionBoostForScore2Q(s2)
                                    weight = baseEdge >= lmW2 ? baseEdge : lmW2
                                    let parent = pathTgParents[i]
                                    w3Delta = parent.valid ? activeLM.trigramDelta(parent: parent, w3: w2, s2: s2) : 0
                                } else {
                                    weight = baseEdge
                                    w3Delta = 0
                                }
                                let splitPenalty = path.count > 0 ? 768 : 0
                                let score = path.score + entryBaseScore + weight + w3Delta - splitPenalty
                                if paths[end].count == beamLimit {
                                    let worst = paths[end][beamLimit &- 1]
                                    if score < worst.score || (score == worst.score && path.count + 1 > worst.count) {
                                        continue
                                    }
                                }
                                retain(Path(entry.text, score: score, previous: path,
                                            keyStart: start, keyEnd: end, midShort: isMidShort,
                                            baseID: entryBaseID, lmID: curLMID), at: end)
                            }
                        }
                    }
                    if !matched { zhMatchedPrefix = false }
                }

                // Seamless bilingual mixed input: allow whitelisted 2-letter tech acronyms (AI/UI/Go/...)
                // and len>=3 English/brand terms without letting 2-letter/element/lowercase English hijack Chinese.
                if enMatchedPrefix, let english {
                    let enRes = try english.lookup(key, short: false, complete: complete, limit: complete ? 8 : 4)
                    if !enRes.hasPrefix {
                        enMatchedPrefix = false
                    } else {
                        let allowedExact = enRes.exact.filter {
                            Self.allowEnglishInChinese($0.text, keyLength: end - start, hasChineseExact: segHasZhFullExact)
                        }
                        if end - start >= 2 {
                            for word in allowedExact.prefix(4) {
                                let eScore = Self.englishScore(word)
                                let eLMID = activeLM != nil ? lmWordIDInt32(word.text, cache: &lmIDCache) : -1
                                for path in beam {
                                    let splitPenalty = path.count > 0 ? 768 : 0
                                    let score = path.score + eScore - splitPenalty
                                    if paths[end].count == beamLimit {
                                        let worst = paths[end][beamLimit &- 1]
                                        if score < worst.score || (score == worst.score && path.count + 1 > worst.count) {
                                            continue
                                        }
                                    }
                                    retain(Path(word.text, score: score, previous: path, baseID: -2, lmID: eLMID), at: end)
                                }
                            }
                        }
                        if complete {
                            englishExact = allowedExact.map { candidate($0.text, keys.count, $0.text) }
                            if keys.count >= 3 && enRes.exact.contains(where: { Self.hasUpperASCII($0.text) }) {
                                hasExactBrandedEn = true
                            }
                            if keys.count >= 3 {
                                englishCompletions = enRes.completions.prefix(6).map { candidate($0.text, keys.count, $0.text) }
                            }
                        }
                    }
                }

                if end == keys.count - 1 {
                    zhAliveAt[start] = zhMatchedPrefix
                    enAliveAt[start] = enMatchedPrefix
                }
                if !zhMatchedPrefix && !enMatchedPrefix {
                    if end < keys.count - 1 {
                        zhAliveAt[start] = false
                        enAliveAt[start] = false
                    }
                    break
                }
                guard initial, matched else { continue }
                var consumed = end
                while consumed < keys.count && keys[consumed] == 39 { consumed += 1 }
                let prevTrans = transitions[0]
                let prevRange = (activeLM != nil && prevLMID >= 0) ? pathBgRanges[0] : emptyRange
                func rankScore(_ e: Entry) -> Int {
                    let baseW = Self.edgeWeight(prevTrans, baseID: e.baseID)
                    if let activeLM, prevLMID >= 0 {
                        let curID = lmWordIDInt32(e.text, cache: &lmIDCache)
                        if curID >= 0 {
                            let w2 = UInt32(curID)
                            let s2 = lmScore2QFast(activeLM, w1: UInt32(prevLMID), range: prevRange, w2: w2,
                                                   uniProb2: Int32(activeLM.unigramProbQ(w2)), cache: &lm2Cache)
                            let lmW = LanguageModelPack.transitionBoostForScore2Q(s2)
                            return e.score + (baseW >= lmW ? baseW : lmW)
                        }
                    }
                    return e.score + baseW
                }
                let scoredExact = exact.map { ($0, rankScore($0)) }.sorted { a, b in
                    if a.0.short != b.0.short { return !a.0.short }
                    if a.1 != b.1 { return a.1 > b.1 }
                    return a.0.text.utf8.lexicographicallyPrecedes(b.0.text.utf8)
                }
                let sortedExact = scoredExact.map { $0.0 }
                let choices = sortedExact.map { candidate($0.text, consumed, $0.text) }
                if consumed == keys.count {
                    pinned = sortedExact.filter { $0.pinned }.map { candidate($0.text, consumed, $0.text) }
                    for e in sortedExact where !e.short && Self.containsHan(e.text) {
                        hasExactZhFull = true
                        if e.freq > topExactZhFreq { topExactZhFreq = e.freq }
                    }
                    wholeExactCount = sortedExact.filter { !$0.short }.count
                    let unique = completions.filter { exactWords.insert($0.text).inserted }
                    for e in unique where Self.containsHan(e.text) && e.freq > topCompletionFreq {
                        topCompletionFreq = e.freq
                    }
                    let compLimit = topLimit > 32 ? min(topLimit, 48) : 32
                    let top = unique.sorted(by: staticOrder).prefix(compLimit)
                    let scoredTop = top.map { ($0, rankScore($0)) }.sorted { a, b in
                        if a.1 != b.1 { return a.1 > b.1 }
                        return a.0.text.utf8.lexicographicallyPrecedes(b.0.text.utf8)
                    }
                    whole = choices + scoredTop.map { candidate($0.0.text, consumed, $0.0.text) }
                } else if !choices.isEmpty {
                    longestPrefix = choices
                    let singleChars = sortedExact.filter { !$0.short && $0.text.count == 1 && Self.containsHan($0.text) }
                    if !singleChars.isEmpty {
                        firstSyllableChars = singleChars.map { candidate($0.text, consumed, $0.text) }
                    }
                }
            }
        }

        let bestPath = paths[keys.count].first.flatMap { $0.count > 0 ? $0 : nil }
        var fuzzy = [(candidate: PinyinCandidate, score: Int, freq: Int)]()
        if pinned.isEmpty && !hasExactBrandedEn && !keys.contains(39) && (2...Self.qwertyLenMax).contains(keys.count) {
            if !hasExactZhFull {
                fuzzy = try fuzzyChinese(
                    raw, previous: previous, generation: generation,
                    phoneticOnly: false, hasExactZhFull: false,
                    allowThreeLetterNeighbor: keys.count == 3,
                    minFreq: 1, probeBudget: Self.fuzzyTotalProbeBudget,
                    transitionCache: &transitionCacheByText
                )
            } else if topExactZhFreq < 5_000 {
                fuzzy = try fuzzyChinese(
                    raw, previous: previous, generation: generation,
                    phoneticOnly: true, hasExactZhFull: true,
                    allowThreeLetterNeighbor: keys.count == 3,
                    minFreq: max(20_000, topExactZhFreq * 5),
                    probeBudget: Self.fuzzyTotalProbeBudget,
                    transitionCache: &transitionCacheByText
                )
            } else if topExactZhFreq < 30_000 {
                fuzzy = try fuzzyChinese(
                    raw, previous: previous, generation: generation,
                    phoneticOnly: true, hasExactZhFull: true,
                    allowThreeLetterNeighbor: false,
                    minFreq: max(2_000, topExactZhFreq * 2),
                    probeBudget: Self.fuzzyTotalProbeBudget,
                    transitionCache: &transitionCacheByText
                )
            } else if topExactZhFreq < 100_000 {
                fuzzy = try fuzzyChinese(
                    raw, previous: previous, generation: generation,
                    phoneticOnly: true, hasExactZhFull: true,
                    allowThreeLetterNeighbor: false,
                    minFreq: max(200_000, topExactZhFreq * 5),
                    probeBudget: 6,
                    transitionCache: &transitionCacheByText
                )
            }
        }
        let blockedByHighFreqCompletion = !fuzzy.isEmpty && topCompletionFreq > 0 && fuzzy[0].freq < topCompletionFreq
        let promoteFuzzy = !hasExactZhFull && !fuzzy.isEmpty && !blockedByHighFreqCompletion && (
            bestPath == nil ||
            (bestPath!.count >= 2 && fuzzy[0].score > bestPath!.score) ||
            (bestPath!.count == 1 && !Self.containsHan(bestPath!.text) && !Self.hasUpperASCII(bestPath!.text) && fuzzy[0].score > bestPath!.score)
        )

        var sentenceRepairs = [(candidate: PinyinCandidate, score: Int, count: Int)]()
        if pinned.isEmpty && !hasExactZhFull && !hasExactBrandedEn && !promoteFuzzy && !keys.contains(39) && (4...32).contains(keys.count) {
            if bestPath == nil || bestPath!.hasMidShort || bestPath!.count >= 2 {
                sentenceRepairs = try repairSentence(
                    raw, previous: previous, prevBaseID: prevBaseID, prevLMID: prevLMID,
                    generation: generation, bestPath: bestPath, hasPrefixCompletions: !whole.isEmpty,
                    transitionCacheByID: &transitionCacheByID,
                    transitionCacheByText: &transitionCacheByText,
                    lmIDCache: &lmIDCache,
                    lm2Cache: &lm2Cache,
                    tgParentCache: &tgParentCache,
                    segCache: &viterbiSegCache
                )
            }
        }
        let promoteSentenceRepair = !sentenceRepairs.isEmpty && (
            bestPath == nil || bestPath!.hasMidShort || sentenceRepairs[0].score > bestPath!.score
        )

        var enTypo = [PinyinCandidate]()
        if !hasExactZhFull && englishExact.isEmpty && englishCompletions.isEmpty && english != nil && keys.count >= 4 && !keys.contains(39) {
            enTypo = try decodeEnglish(raw, limit: 3).map { candidate($0, keys.count, $0) }
        }
        let enSuggested = !englishCompletions.isEmpty ? englishCompletions : enTypo
        let promoteEnSuggested = !hasExactZhFull && !promoteFuzzy && !promoteSentenceRepair && englishExact.isEmpty && !enSuggested.isEmpty &&
            Self.hasUpperASCII(enSuggested[0].text) &&
            (bestPath == nil || (bestPath!.count >= 2 && Self.hasASCIILetter(bestPath!.text)))

        var result = pinned
        if promoteFuzzy {
            result += fuzzy.map { $0.candidate }
        }
        if promoteSentenceRepair {
            result += sentenceRepairs.map { $0.candidate }
        }
        if promoteEnSuggested {
            result += enSuggested
        }
        if let best = bestPath {
            result.append(candidate(best.text, keys.count, best.last))
            if lm != nil && !hasExactZhFull,
               let second = paths[keys.count].dropFirst().first(where: { $0.count > 0 && $0.text != best.text }),
               best.score - second.score <= 320 {
                result.append(candidate(second.text, keys.count, second.last))
            }
        }
        if !promoteSentenceRepair && !sentenceRepairs.isEmpty {
            result += sentenceRepairs.map { $0.candidate }
        }
        if !promoteFuzzy && !hasExactZhFull {
            result += fuzzy.map { $0.candidate }
        }
        if !englishExact.isEmpty {
            if whole.isEmpty {
                result += englishExact
            } else if let firstWhole = whole.first {
                result.append(firstWhole)
                result += englishExact.prefix(2)
                result += whole.dropFirst()
                result += englishExact.dropFirst(2)
            } else {
                result += englishExact
            }
        } else if hasExactZhFull && !fuzzy.isEmpty {
            let splitAt = min(wholeExactCount, whole.count)
            result += whole.prefix(splitAt)
            result += fuzzy.map { $0.candidate }
            result += whole.dropFirst(splitAt)
        } else {
            result += whole
        }
        if !promoteEnSuggested && whole.isEmpty && !enSuggested.isEmpty {
            result += enSuggested
        }
        result += longestPrefix
        if !firstSyllableChars.isEmpty {
            result += firstSyllableChars
        }
        if !promoteEnSuggested && !enSuggested.isEmpty && !whole.isEmpty {
            result += enSuggested.prefix(2)
        }
        if result.isEmpty { result.append(candidate(raw, keys.count, "")) }
        var seen = [Int: Set<String>]()
        let finalResult = result.filter { seen[$0.consumed, default: []].insert($0.text).inserted }
        let savedPaths = Array(paths.prefix(keys.count))
        sessionCache.store(SessionPrefixCache.Snapshot(
            raw: keys,
            previous: previous,
            topLimit: topLimit,
            paths: savedPaths,
            bestPrefix: longestPrefix,
            firstSyllableChars: firstSyllableChars,
            zhAliveAt: zhAliveAt,
            enAliveAt: enAliveAt,
            lastResult: finalResult
        ))
        return finalResult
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
        107: [109, 106, 105, 111, 108], // k: m j i o l
        108: [107, 111, 112],           // l
        109: [110, 106, 107],           // m
        110: [109, 98, 104, 106],       // n: m b h j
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
