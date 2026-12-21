import Foundation
#if canImport(UIKit)
import UIKit
#endif

// Strictly in-memory index over Apple's UILexicon (system Text Replacement shortcuts +
// Contacts / supplementary names). Never persists to disk, Keychain, UserDefaults, or logs,
// and never returns candidates for secure (password) fields.

struct LexiconItem: Equatable, Sendable {
    let userInput: String
    let documentText: String
}

struct LexiconPhrase: Equatable, Sendable {
    let shortcut: String
    let text: String
}

struct LexiconMatches: Equatable, Sendable {
    let exactReplacements: [String]
    let prefixReplacements: [String]
    let supplementaryWords: [String]

    static let empty = LexiconMatches(exactReplacements: [], prefixReplacements: [], supplementaryWords: [])

    var isEmpty: Bool {
        exactReplacements.isEmpty && prefixReplacements.isEmpty && supplementaryWords.isEmpty
    }
}

struct SupplementaryLexicon: Sendable {
    static let maxEntries = 2_000
    static let maxEntryBytes = 256
    static let maxPrefixReplacements = 2
    static let maxSupplementaryWords = 4
    static let empty = SupplementaryLexicon(items: [])

    private struct IndexedEntry: Sendable {
        let key: String
        let text: String
    }

    private let exactReplacements: [String: [String]]
    private let sortedReplacements: [IndexedEntry]
    private let sortedWords: [IndexedEntry]

    let replacementCount: Int
    let wordCount: Int
    var count: Int { replacementCount + wordCount }
    var isEmpty: Bool { count == 0 }

    func commonPhrases(limit: Int = 60, secure: Bool = false) -> [LexiconPhrase] {
        guard !secure, limit > 0, !sortedReplacements.isEmpty else { return [] }
        return sortedReplacements.prefix(limit).map {
            LexiconPhrase(shortcut: $0.key, text: $0.text)
        }
    }

    init(items: [LexiconItem]) {
        var exactMap = [String: [String]]()
        var replacementPairs = [IndexedEntry]()
        var seenReplacementPairs = Set<String>()
        var wordCandidates = [String: String]()
        var wordOrder = [String]()

        // Pass 1: prioritize system Text Replacement / explicit mappings so a large address book
        // never evicts user-defined shortcuts under the maxEntries budget.
        for item in items {
            if replacementPairs.count >= Self.maxEntries { break }
            guard let normalized = Self.sanitize(item) else { continue }
            guard normalized.key != normalized.docLower else { continue }

            let dedupKey = normalized.key + "\u{0}" + normalized.documentText
            guard seenReplacementPairs.insert(dedupKey).inserted else { continue }
            exactMap[normalized.key, default: []].append(normalized.documentText)
            replacementPairs.append(IndexedEntry(key: normalized.key, text: normalized.documentText))
        }

        // Pass 2: fill remaining capacity with ASCII/English Contacts & supplementary words
        // (userInput.lowercased() == documentText.lowercased()). Never fabricate fake pinyin
        // for pure CJK/non-ASCII contact names.
        let wordBudget = Self.maxEntries - replacementPairs.count
        if wordBudget > 0 {
            for item in items {
                guard let normalized = Self.sanitize(item) else { continue }
                guard normalized.key == normalized.docLower else { continue }
                guard Self.isSearchableASCIIWord(normalized.key) else { continue }

                if let existing = wordCandidates[normalized.key] {
                    if !Self.hasUpperASCII(existing) && Self.hasUpperASCII(normalized.documentText) {
                        wordCandidates[normalized.key] = normalized.documentText
                    }
                } else {
                    guard wordOrder.count < wordBudget else { break }
                    wordCandidates[normalized.key] = normalized.documentText
                    wordOrder.append(normalized.key)
                }
            }
        }

        replacementPairs.sort { lhs, rhs in
            if lhs.key != rhs.key { return lhs.key < rhs.key }
            return lhs.text < rhs.text
        }
        var words = wordOrder.compactMap { key -> IndexedEntry? in
            guard let text = wordCandidates[key] else { return nil }
            return IndexedEntry(key: key, text: text)
        }
        words.sort { lhs, rhs in
            if lhs.key != rhs.key { return lhs.key < rhs.key }
            return lhs.text < rhs.text
        }

        self.exactReplacements = exactMap
        self.sortedReplacements = replacementPairs
        self.sortedWords = words
        self.replacementCount = replacementPairs.count
        self.wordCount = words.count
    }

    func match(_ input: String, secure: Bool = false) -> LexiconMatches {
        guard !secure, !isEmpty, !input.isEmpty, input.utf8.count <= Self.maxEntryBytes else {
            return .empty
        }
        let query = input.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !query.isEmpty, query.utf8.count <= Self.maxEntryBytes else {
            return .empty
        }

        var usedTexts = Set<String>()
        var exact = [String]()
        if let hits = exactReplacements[query] {
            for text in hits where usedTexts.insert(text).inserted {
                exact.append(text)
            }
        }

        var prefix = [String]()
        var words = [String]()
        if query.count >= 2 {
            // Prefix matches for Text Replacements (strictly longer than query, max 2)
            let repStart = Self.lowerBound(in: sortedReplacements, key: query)
            var idx = repStart
            while idx < sortedReplacements.count && prefix.count < Self.maxPrefixReplacements {
                let entry = sortedReplacements[idx]
                guard entry.key.hasPrefix(query) else { break }
                if entry.key != query && entry.key.count >= 2 && usedTexts.insert(entry.text).inserted {
                    prefix.append(entry.text)
                }
                idx += 1
            }

            // Exact & prefix matches for ASCII Contacts / supplementary words (>= 2 chars)
            let wordStart = Self.lowerBound(in: sortedWords, key: query)
            var exactWords = [String]()
            var prefixWords = [String]()
            var wIdx = wordStart
            while wIdx < sortedWords.count && (exactWords.count + prefixWords.count) < Self.maxSupplementaryWords {
                let entry = sortedWords[wIdx]
                guard entry.key.hasPrefix(query) else { break }
                if usedTexts.insert(entry.text).inserted {
                    if entry.key == query {
                        exactWords.append(entry.text)
                    } else {
                        prefixWords.append(entry.text)
                    }
                }
                wIdx += 1
            }
            words = exactWords + prefixWords
        }

        if exact.isEmpty && prefix.isEmpty && words.isEmpty {
            return .empty
        }
        return LexiconMatches(
            exactReplacements: exact,
            prefixReplacements: prefix,
            supplementaryWords: words
        )
    }

    // Merges matched Text Replacements and ASCII supplementary names into Chinese composing candidates.
    // Exact Text Replacements are pinned to slot 0 with consumed == raw.count so Space commits the full phrase.
    func mergeChineseCandidates(
        raw: String,
        decoded: [PinyinCandidate],
        generation: Int,
        secure: Bool = false
    ) -> [PinyinCandidate] {
        guard !secure, !raw.isEmpty else { return decoded }
        let matches = match(raw, secure: false)
        guard !matches.isEmpty else { return decoded }

        let consumed = raw.count
        var result = [PinyinCandidate]()
        result.reserveCapacity(decoded.count + matches.exactReplacements.count + matches.prefixReplacements.count + matches.supplementaryWords.count)

        var lexiconTexts = Set<String>()
        func appendLexicon(_ text: String) {
            if lexiconTexts.insert(text).inserted {
                result.append(PinyinCandidate(text: text, consumed: consumed, last: text, generation: generation))
            }
        }

        // Exact Text Replacements always occupy the top slots (Space commits directly).
        for text in matches.exactReplacements {
            appendLexicon(text)
        }

        let hasWholeDecoded = decoded.first.map { $0.consumed == consumed && !$0.last.isEmpty } ?? false
        var decodedStart = 0

        if !matches.exactReplacements.isEmpty {
            // Prefix Text Replacements follow right after exact matches.
            for text in matches.prefixReplacements {
                appendLexicon(text)
            }
        } else if hasWholeDecoded {
            // Preserve #1 whole-pinyin candidate on Space when there is no exact shortcut match,
            // surfacing prefix shortcuts right behind it.
            let first = decoded[0]
            if !lexiconTexts.contains(first.text) {
                result.append(first)
                lexiconTexts.insert(first.text)
            }
            decodedStart = 1
            for text in matches.prefixReplacements {
                appendLexicon(text)
            }
        } else {
            // No whole-pinyin match (e.g. non-pinyin Latin prefix like "om"): surface prefix shortcuts first.
            for text in matches.prefixReplacements {
                appendLexicon(text)
            }
        }

        // Contacts / ASCII supplementary words for mixed zh-en input:
        // surface before partial/fallback pinyin candidates, or right after top Chinese match.
        if !matches.supplementaryWords.isEmpty {
            if hasWholeDecoded && decodedStart == 0 {
                let first = decoded[0]
                if !lexiconTexts.contains(first.text) {
                    result.append(first)
                    lexiconTexts.insert(first.text)
                }
                decodedStart = 1
            }
            for text in matches.supplementaryWords {
                appendLexicon(text)
            }
        }

        // Append remaining decoded candidates without duplicating any lexicon-injected text.
        var seenDecoded = [Int: Set<String>]()
        for item in decoded.dropFirst(decodedStart) {
            if lexiconTexts.contains(item.text) { continue }
            if seenDecoded[item.consumed, default: []].insert(item.text).inserted {
                result.append(item)
            }
        }
        return result
    }

    // Merges matched Text Replacements and Contacts names into English suggestion slots.
    func mergeEnglishSuggestions(
        word: String,
        baseSuggestions: [String],
        limit: Int = 3,
        secure: Bool = false
    ) -> [String] {
        let matches = secure ? LexiconMatches.empty : match(word, secure: false)
        return Self.mergeEnglishSuggestions(
            word: word,
            matches: matches,
            baseSuggestions: baseSuggestions,
            limit: limit
        )
    }

    static func mergeEnglishSuggestions(
        word: String,
        matches: LexiconMatches,
        baseSuggestions: [String],
        limit: Int = 3
    ) -> [String] {
        guard limit > 0, !word.isEmpty else { return [] }
        let lowerWord = word.lowercased()

        var result = [String]()
        result.reserveCapacity(limit)
        var seen = Set<String>()

        func push(_ text: String) {
            guard result.count < limit, text != word, seen.insert(text).inserted else { return }
            result.append(text)
        }

        // 1. Exact Text Replacements pinned to slot 0.
        for text in matches.exactReplacements {
            push(text)
        }
        // 2. Prefix Text Replacements right behind exact matches (up to 2).
        for text in matches.prefixReplacements {
            push(text)
        }
        // 3. Exact case-insensitive contact / supplementary word matches (e.g. "evlic" -> "Evlic").
        var prefixContacts = [String]()
        for text in matches.supplementaryWords {
            if text.lowercased() == lowerWord {
                push(text)
            } else {
                prefixContacts.append(text)
            }
        }

        // 4. Blend base dictionary/spellchecker suggestions with prefix contact completions.
        let filteredBase = baseSuggestions.filter { $0 != word && !seen.contains($0) }
        if let topBase = filteredBase.first {
            push(topBase)
            for contact in prefixContacts {
                push(contact)
            }
            for item in filteredBase.dropFirst() {
                push(item)
            }
        } else {
            for contact in prefixContacts {
                push(contact)
            }
        }
        return result
    }

    // MARK: - Private Helpers

    private struct SanitizedItem {
        let key: String
        let documentText: String
        let docLower: String
    }

    private static func sanitize(_ item: LexiconItem) -> SanitizedItem? {
        guard !item.userInput.isEmpty, !item.documentText.isEmpty,
              item.userInput.utf8.count <= maxEntryBytes,
              item.documentText.utf8.count <= maxEntryBytes else {
            return nil
        }
        let trimmedInput = item.userInput.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedInput.isEmpty,
              !trimmedInput.utf8.contains(where: { $0 < 0x20 || $0 == 0x7F }) else {
            return nil
        }
        guard !item.documentText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
              !item.documentText.utf8.contains(0) else {
            return nil
        }
        return SanitizedItem(
            key: trimmedInput.lowercased(),
            documentText: item.documentText,
            docLower: item.documentText.lowercased()
        )
    }

    private static func isSearchableASCIIWord(_ lowerKey: String) -> Bool {
        var hasLetter = false
        for byte in lowerKey.utf8 {
            if byte >= 97 && byte <= 122 {
                hasLetter = true
            } else if byte <= 0x20 || byte >= 0x7F {
                return false
            }
        }
        return hasLetter
    }

    private static func hasUpperASCII(_ text: String) -> Bool {
        text.utf8.contains { $0 >= 65 && $0 <= 90 }
    }

    private static func lowerBound(in entries: [IndexedEntry], key: String) -> Int {
        var low = 0
        var high = entries.count
        while low < high {
            let mid = low + (high - low) / 2
            if entries[mid].key < key {
                low = mid + 1
            } else {
                high = mid
            }
        }
        return low
    }
}

#if canImport(UIKit)
extension SupplementaryLexicon {
    static func extractItems(from lexicon: UILexicon) -> [LexiconItem] {
        lexicon.entries.map {
            LexiconItem(userInput: $0.userInput, documentText: $0.documentText)
        }
    }

    init(lexicon: UILexicon) {
        self.init(items: Self.extractItems(from: lexicon))
    }
}
#endif
