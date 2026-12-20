import Foundation

struct PinyinCandidate {
    let text: String, consumed: Int, last: String, generation: Int
}

struct PinyinDecoder {
    let base: MPYFile?
    let personal: MPYFile?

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

    private func merge(_ regular: [MPYFile.Word], _ custom: [MPYFile.Word], short: Bool) throws -> [Entry] {
        var items = [String: Entry]()
        for word in regular + custom where items[word.text] == nil {
            let b = try regular.first { $0.text == word.text } ?? base?.find(word.text)
            let p = try custom.first { $0.text == word.text } ?? personal?.find(word.text)
            items[word.text] = Entry(text: word.text, baseID: b?.id, personalID: p?.id,
                freq: max(b?.freq ?? 0, p?.freq ?? 0), bonus: max(b?.bonus ?? 0, p?.bonus ?? 0),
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
        try (base?.next(last) ?? []).map {
            PinyinCandidate(text: $0.0.text, consumed: 0, last: $0.0.text, generation: generation)
        }
    }

    func decode(_ raw: String, previous: String = "", generation: Int = 0) throws -> [PinyinCandidate] {
        let keys = Array(raw.utf8)
        guard (1...64).contains(keys.count), keys.allSatisfy({ $0 == 39 || (97...122).contains($0) }) else { return [] }
        var paths = [[Path]](repeating: [], count: keys.count + 1)
        paths[0] = [Path(previous)]
        var whole = [PinyinCandidate](), prefix = [PinyinCandidate](), pinned = [PinyinCandidate]()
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
            for end in (start + 1)...keys.count {
                if keys[end - 1] == 39 { break }
                let key = String(decoding: keys[start..<end], as: UTF8.self)
                let complete = initial && end == keys.count
                var exact = [Entry](), completions = [Entry]()
                var exactWords = Set<String>()
                var matched = false
                for short in [false, true] {
                    let limit = initial ? 32 : 16
                    let regular = try base?.lookup(key, short: short, complete: complete, limit: limit)
                    let custom = try personal?.lookup(key, short: short, complete: complete, limit: limit)
                    matched = matched || regular?.hasPrefix == true || custom?.hasPrefix == true
                    let entries = try merge(regular?.exact ?? [], custom?.exact ?? [], short: short)
                        .filter { exactWords.insert($0.text).inserted }
                    exact += entries.prefix(limit)
                    if complete {
                        completions += try merge(regular?.completions ?? [], custom?.completions ?? [], short: false)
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
                if !matched { break }
                guard initial else { continue }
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
                    let top = unique.sorted(by: staticOrder).prefix(32)
                    whole = choices + top.sorted(by: ranked).map { candidate($0.text, consumed, $0.text) }
                } else if !choices.isEmpty { prefix = choices }
            }
        }
        var result = pinned
        if let best = paths[keys.count].first, best.count > 0 {
            result.append(candidate(best.text, keys.count, best.last))
        }
        result += whole
        result += prefix
        if result.isEmpty { result.append(candidate(raw, keys.count, "")) }
        var seen = [Int: Set<String>]()
        return result.filter { seen[$0.consumed, default: []].insert($0.text).inserted }
    }
}
