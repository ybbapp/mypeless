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

    private static func containsHan(_ text: String) -> Bool {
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

    private static func generateChineseFuzzyVariants(_ raw: String, phoneticOnly: Bool) -> [(String, Int)] {
        let bytes = Array(raw.utf8)
        guard (2...20).contains(bytes.count), !bytes.contains(39) else { return [] }
        var out = [(String, Int)]()
        var seen: [String: Int] = [raw: 0]
        func add(_ s: String, _ penalty: Int) {
            guard !s.isEmpty, s.utf8.count <= 24, out.count < 32 else { return }
            if let prev = seen[s] {
                if penalty < prev {
                    seen[s] = penalty
                    if let idx = out.firstIndex(where: { $0.0 == s }) {
                        out[idx].1 = penalty
                    }
                }
                return
            }
            seen[s] = penalty
            out.append((s, penalty))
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
            if changed {
                add(String(decoding: copy, as: UTF8.self), 160)
            }
        }
        for (from, to) in [("lue", "lve"), ("lve", "lue"), ("nue", "nve"), ("nve", "nue")] {
            if let r = raw.range(of: from) {
                var s = raw
                s.replaceSubrange(r, with: to)
                add(s, 160)
            }
        }
        if bytes.count <= 4 {
            for (from, to) in [("lu", "lv"), ("lv", "lu"), ("nu", "nv"), ("nv", "nu")] {
                if let r = raw.range(of: from) {
                    var s = raw
                    s.replaceSubrange(r, with: to)
                    add(s, 160)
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
            if i + 1 < bytes.count && bytes[i + 1] == 104 { // 'h'
                sites.append((i, true))
            } else if i + 1 < bytes.count && isPinyinVowel(bytes[i + 1]) {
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
            add(String(decoding: applySite(bytes, st), as: UTF8.self), 160)
        }
        if sites.count == 2 {
            let both = applySite(applySite(bytes, sites[1]), sites[0])
            add(String(decoding: both, as: UTF8.self), 192)
        }

        // 3. Front / back nasals (an<->ang, en<->eng, in<->ing), merged ng+g (yingai->yinggai), in->ian
        if bytes.count >= 2 {
            for i in 0..<(bytes.count - 1) {
                let v = bytes[i]
                guard bytes[i + 1] == 110, v == 97 || v == 101 || v == 105 || v == 111 else { continue } // a e i o + n
                if i + 2 < bytes.count && bytes[i + 2] == 103 { // 'g'
                    if i + 3 < bytes.count {
                        let nxt = bytes[i + 3]
                        if nxt == 97 || nxt == 101 || nxt == 111 || nxt == 117 { // a e o u
                            var copy = bytes
                            copy.insert(103, at: i + 3)
                            add(String(decoding: copy, as: UTF8.self), 160)
                        }
                    }
                    if v != 111 { // not 'o'
                        var copy = bytes
                        copy.remove(at: i + 2)
                        add(String(decoding: copy, as: UTF8.self), 160)
                    }
                } else if i + 2 == bytes.count || !isPinyinVowel(bytes[i + 2]) {
                    if v != 111 {
                        var copy = bytes
                        copy.insert(103, at: i + 2)
                        add(String(decoding: copy, as: UTF8.self), 160)
                        if v == 105 { // in -> ian
                            var ian = bytes
                            ian.insert(97, at: i + 1)
                            add(String(decoding: ian, as: UTF8.self), 200)
                        }
                    }
                }
            }
        }

        if phoneticOnly || bytes.count < 4 { return out }

        // 4. Double-tap deduplication (niihao->nihao, wommen->women)
        for i in 0..<(bytes.count - 1) where bytes[i] == bytes[i + 1] {
            var copy = bytes
            copy.remove(at: i)
            add(String(decoding: copy, as: UTF8.self), 192)
        }

        // 5. Adjacent transposition (nhiao->nihao, womne->women, shenem->shenme, kyei->keyi)
        for i in 0..<(bytes.count - 1) where bytes[i] != bytes[i + 1] {
            var copy = bytes
            copy.swapAt(i, i + 1)
            add(String(decoding: copy, as: UTF8.self), 224)
        }

        // 6. Missing trailing letter for multi-syllable phrases (buhaoyis->buhaoyisi)
        if bytes.count >= 5 {
            for tail: UInt8 in [105, 101, 97, 111, 117, 103, 110] { // i e a o u g n
                var copy = bytes
                copy.append(tail)
                add(String(decoding: copy, as: UTF8.self), 256)
            }
        }
        return out
    }

    private static func generateQWERTYNeighborVariants(_ raw: String) -> [(String, Int)] {
        let bytes = Array(raw.utf8)
        guard (4...12).contains(bytes.count), !bytes.contains(39) else { return [] }
        var out = [(String, Int)]()
        var seen: Set<String> = [raw]
        for i in bytes.indices {
            guard let neighbors = qwertyNeighbors[bytes[i]] else { continue }
            for n in neighbors {
                var copy = bytes
                copy[i] = n
                let s = String(decoding: copy, as: UTF8.self)
                if seen.insert(s).inserted {
                    out.append((s, 320))
                    if out.count >= 32 { return out }
                }
            }
        }
        return out
    }

    private func fuzzyChinese(_ raw: String, previous: String, generation: Int,
                              phoneticOnly: Bool, minFreq: Int) throws -> [(candidate: PinyinCandidate, score: Int, freq: Int)] {
        let prevTransitions: [(Int, Int)]
        if !previous.isEmpty, let base, let word = try base.find(previous) {
            prevTransitions = try base.successors(word.id)
        } else {
            prevTransitions = []
        }
        var hits = [String: (entry: Entry, score: Int)]()
        func probe(_ variants: [(String, Int)]) throws {
            for (vKey, penalty) in variants {
                try Task.checkCancellation()
                let regular = try base?.lookup(vKey, short: false, complete: false, limit: 3)
                let custom = try personal?.lookup(vKey, short: false, complete: false, limit: 3)
                var domainExact = [MPYFile.Word]()
                for pack in domains {
                    domainExact += try pack.lookup(vKey, short: false, complete: false, limit: 3).exact
                }
                let entries = try merge(regular?.exact ?? [], custom?.exact ?? [], domainWords: domainExact, short: false)
                for entry in entries.prefix(3) {
                    guard Self.containsHan(entry.text), entry.freq >= minFreq else { continue }
                    let weight = prevTransitions.first { $0.0 == entry.baseID }?.1 ?? 0
                    let s = entry.score + weight - penalty
                    if let old = hits[entry.text], old.score >= s { continue }
                    hits[entry.text] = (entry, s)
                }
            }
        }
        try probe(Self.generateChineseFuzzyVariants(raw, phoneticOnly: phoneticOnly))
        let bestPhaseAFreq = hits.values.map { $0.entry.freq }.max() ?? 0
        if !phoneticOnly && bestPhaseAFreq < 50_000 {
            try probe(Self.generateQWERTYNeighborVariants(raw))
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
        var wholeExactCount = 0
        var hasExactZhFull = false
        var topExactZhFreq = 0
        var englishExact = [PinyinCandidate](), englishCompletions = [PinyinCandidate]()
        var hasExactBrandedEn = false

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
                        matched = matched || regular?.hasPrefix == true || custom?.hasPrefix == true || domainMatched
                        let rawEntries = try merge(regular?.exact ?? [], custom?.exact ?? [], domainWords: domainExact, short: short)
                        let entries = rawEntries.filter { entry in
                            if short {
                                if !Self.containsHan(entry.text) { return false }
                                if !complete && Self.hasASCIILetter(entry.text) { return false }
                            }
                            return exactWords.insert(entry.text).inserted
                        }
                        if !short && entries.contains(where: { Self.containsHan($0.text) }) {
                            segHasZhFullExact = true
                        }
                        exact += entries.prefix(fetchLimit)
                        if complete {
                            completions += try merge(regular?.completions ?? [], custom?.completions ?? [], domainWords: domainComp, short: false)
                        }
                        for entry in entries.prefix(16) {
                            let midShortPenalty = (short && end - start == 1 && end < keys.count) ? 576 : 0
                            for (i, path) in paths[start].enumerated() {
                                let weight = transitions[i].first { $0.0 == entry.baseID }?.1 ?? 0
                                let splitPenalty = path.count > 0 ? 768 : 0
                                let score = path.score + entry.score + weight - splitPenalty - midShortPenalty
                                retain(Path(entry.text, score: score, previous: path), at: end)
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
                                for path in paths[start] {
                                    let splitPenalty = path.count > 0 ? 768 : 0
                                    let score = path.score + eScore - splitPenalty
                                    retain(Path(word.text, score: score, previous: path), at: end)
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
                    for e in exact where !e.short && Self.containsHan(e.text) {
                        hasExactZhFull = true
                        if e.freq > topExactZhFreq { topExactZhFreq = e.freq }
                    }
                    wholeExactCount = exact.filter { !$0.short }.count
                    let unique = completions.filter { exactWords.insert($0.text).inserted }
                    let compLimit = topLimit > 32 ? min(topLimit, 48) : 32
                    let top = unique.sorted(by: staticOrder).prefix(compLimit)
                    whole = choices + top.sorted(by: ranked).map { candidate($0.text, consumed, $0.text) }
                } else if !choices.isEmpty { prefix = choices }
            }
        }

        let bestPath = paths[keys.count].first.flatMap { $0.count > 0 ? $0 : nil }
        var fuzzy = [(candidate: PinyinCandidate, score: Int, freq: Int)]()
        if pinned.isEmpty && !hasExactBrandedEn && !keys.contains(39) && (2...20).contains(keys.count) {
            if !hasExactZhFull {
                fuzzy = try fuzzyChinese(raw, previous: previous, generation: generation, phoneticOnly: false, minFreq: 1)
            } else if topExactZhFreq < 30_000 {
                fuzzy = try fuzzyChinese(raw, previous: previous, generation: generation,
                                         phoneticOnly: true, minFreq: max(2000, topExactZhFreq * 2))
            }
        }
        let promoteFuzzy = !hasExactZhFull && !fuzzy.isEmpty && (
            bestPath == nil ||
            (bestPath!.count >= 2 && fuzzy[0].score > bestPath!.score) ||
            (bestPath!.count == 1 && !Self.containsHan(bestPath!.text) && !Self.hasUpperASCII(bestPath!.text) && fuzzy[0].score > bestPath!.score)
        )

        var enTypo = [PinyinCandidate]()
        if !hasExactZhFull && englishExact.isEmpty && englishCompletions.isEmpty && english != nil && keys.count >= 4 && !keys.contains(39) {
            enTypo = try decodeEnglish(raw, limit: 3).map { candidate($0, keys.count, $0) }
        }
        let enSuggested = !englishCompletions.isEmpty ? englishCompletions : enTypo
        let promoteEnSuggested = !hasExactZhFull && !promoteFuzzy && englishExact.isEmpty && !enSuggested.isEmpty &&
            Self.hasUpperASCII(enSuggested[0].text) &&
            (bestPath == nil || (bestPath!.count >= 2 && Self.hasASCIILetter(bestPath!.text)))

        var result = pinned
        if promoteFuzzy {
            result += fuzzy.map { $0.candidate }
        }
        if promoteEnSuggested {
            result += enSuggested
        }
        if let best = bestPath {
            result.append(candidate(best.text, keys.count, best.last))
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
        result += prefix
        if !promoteEnSuggested && !enSuggested.isEmpty && !whole.isEmpty {
            result += enSuggested.prefix(2)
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
