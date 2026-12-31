import Foundation

struct PinyinSession {
    enum Event: Equatable {
        case type(String), delete, space, enter, toggle, numbers, page(Int), pick(Int), pickCandidate(Int), reset
    }
    enum Action: Equatable { case insert(String), delete, limit }
    struct CommittedWord: Equatable {
        let text: String
        let keys: String
        let previous: String
        let isAssociation: Bool
    }
    struct SelectedSegment: Equatable, Codable {
        let text: String
        let keys: String
        let last: String
    }

    struct ComposingSnapshot: Equatable, Codable {
        let raw: String
        let cursorOffset: Int
        let selectedSegments: [SelectedSegment]
        let lastMarkedText: String

        var isEmpty: Bool {
            raw.isEmpty && selectedSegments.isEmpty
        }

        var expectedPreedit: String {
            let sel = selectedSegments.map(\.text).joined()
            guard !raw.isEmpty else { return sel }
            let formatted = PinyinDecoder.formatPreedit(raw)
            return sel.isEmpty ? formatted : "\(sel) \(formatted)"
        }
    }

    struct SuspendedComposingRecord: Equatable, Codable {
        static let defaultTTL: TimeInterval = 30.0

        let documentID: String
        let snapshot: ComposingSnapshot
        let savedAt: TimeInterval

        // Returns matched cursor offset inside `snapshot.lastMarkedText` if the record is
        // unexpired, belongs to the same document, and still matches host context.
        func matchedCursor(
            currentDocumentID: String?,
            beforeInput: String,
            afterInput: String,
            hasSelection: Bool,
            now: TimeInterval,
            ttl: TimeInterval = defaultTTL
        ) -> Int? {
            guard !hasSelection else { return nil }
            let age = now - savedAt
            guard age >= 0, age <= ttl else { return nil }
            guard let currentDocumentID, !currentDocumentID.isEmpty, currentDocumentID == documentID else {
                return nil
            }
            let target = snapshot.lastMarkedText
            guard !target.isEmpty else { return nil }
            return PinyinSession.matchMarkedTextInternalCursor(
                before: beforeInput,
                after: afterInput,
                markedText: target
            )
        }
    }

    private struct Segment { let text: String, keys: String, last: String }
    private var stack = [Segment]()
    private var undo = false
    private var recent = ""
    private(set) var raw = ""
    private(set) var cursorOffset = 0
    private(set) var generation = 0
    private(set) var page = 0
    private(set) var candidates = [PinyinCandidate]()
    private(set) var staleCandidates = [PinyinCandidate]()
    private(set) var lastCommit: CommittedWord?
    private(set) var chinese = true
    private(set) var fieldForcesEnglish = false
    private var fieldLanguageOverride: Bool?
    private(set) var voice = false
    private(set) var secure = false
    var effectiveChinese: Bool {
        guard !secure else { return false }
        if fieldForcesEnglish { return fieldLanguageOverride ?? false }
        return chinese
    }
    var enabled: Bool { effectiveChinese && !voice }
    var previous: String { stack.last?.last ?? recent }
    var composing: Bool { !raw.isEmpty || !stack.isEmpty }
    var isCursorAtEnd: Bool { cursorOffset == raw.count }
    var selected: String { stack.map { $0.text }.joined() }
    var rawPreedit: String { selected + raw }
    var preedit: String {
        let sel = selected
        guard !raw.isEmpty else { return sel }
        let formatted = PinyinDecoder.formatPreedit(raw)
        return sel.isEmpty ? formatted : "\(sel) \(formatted)"
    }

    func makeComposingSnapshot(lastMarkedText: String) -> ComposingSnapshot? {
        guard composing, enabled else { return nil }
        let segments = stack.map { SelectedSegment(text: $0.text, keys: $0.keys, last: $0.last) }
        let effectiveMarked = lastMarkedText.isEmpty ? preedit : lastMarkedText
        return ComposingSnapshot(
            raw: raw,
            cursorOffset: min(max(0, cursorOffset), raw.count),
            selectedSegments: segments,
            lastMarkedText: effectiveMarked
        )
    }

    @discardableResult
    mutating func restore(from snapshot: ComposingSnapshot) -> Bool {
        guard enabled, !snapshot.isEmpty else { return false }
        let totalKeys = snapshot.raw.count + snapshot.selectedSegments.reduce(0) { $0 + $1.keys.count }
        guard totalKeys <= 64 else { return false }
        guard snapshot.raw.utf8.allSatisfy({ $0 == 39 || (97...122).contains($0) }) else { return false }
        stack = snapshot.selectedSegments.map { Segment(text: $0.text, keys: $0.keys, last: $0.last) }
        raw = snapshot.raw
        cursorOffset = min(max(0, snapshot.cursorOffset), raw.count)
        recent = stack.last?.last ?? ""
        undo = raw.isEmpty && !stack.isEmpty
        staleCandidates = []
        invalidate(preserveStale: false)
        return true
    }

    static func displayCursorOffset(rawOffset: Int, in formattedRaw: String) -> Int {
        guard rawOffset > 0 else { return 0 }
        var consumedRaw = 0
        var displayIdx = 0
        for ch in formattedRaw {
            displayIdx += 1
            if ch != " " {
                consumedRaw += 1
                if consumedRaw == rawOffset {
                    return displayIdx
                }
            }
        }
        return formattedRaw.count
    }

    static func rawOffset(forDisplayOffset displayOffset: Int, in formattedRaw: String, rawLength: Int) -> Int {
        guard rawLength > 0, displayOffset > 0 else { return 0 }
        let clampedDisplay = min(displayOffset, formattedRaw.count)
        var consumedRaw = 0
        for (i, ch) in formattedRaw.enumerated() {
            if i >= clampedDisplay { break }
            if ch != " " {
                consumedRaw += 1
            }
        }
        return min(max(0, consumedRaw), rawLength)
    }

    static func matchMarkedTextInternalCursor(before: String, after: String, markedText: String) -> Int? {
        guard !markedText.isEmpty else { return nil }
        let total = markedText.count
        for split in stride(from: total, through: 0, by: -1) {
            let idx = markedText.index(markedText.startIndex, offsetBy: split)
            if before.hasSuffix(markedText[..<idx]) && after.hasPrefix(markedText[idx...]) {
                return split
            }
        }
        return nil
    }

    func fullDisplayCursorOffset() -> Int {
        let sel = selected
        guard !raw.isEmpty else { return sel.count }
        let formatted = PinyinDecoder.formatPreedit(raw)
        let prefixLen = sel.isEmpty ? 0 : (sel.count + 1)
        return prefixLen + Self.displayCursorOffset(rawOffset: cursorOffset, in: formatted)
    }

    func rawOffset(forFullDisplayOffset displayOffset: Int) -> Int {
        let sel = selected
        guard !raw.isEmpty else { return 0 }
        let prefixLen = sel.isEmpty ? 0 : (sel.count + 1)
        if displayOffset <= prefixLen { return 0 }
        let formatted = PinyinDecoder.formatPreedit(raw)
        return Self.rawOffset(forDisplayOffset: displayOffset - prefixLen, in: formatted, rawLength: raw.count)
    }

    @discardableResult
    mutating func moveCursor(delta: Int) -> Bool {
        setCursor(cursorOffset + delta)
    }

    @discardableResult
    mutating func setCursor(_ index: Int) -> Bool {
        let clamped = min(max(0, index), raw.count)
        guard clamped != cursorOffset else { return false }
        cursorOffset = clamped
        undo = false
        return true
    }
    var visible: [PinyinCandidate] { Array(candidates.dropFirst(page * 5).prefix(5)) }
    var more: Bool { (page + 1) * 5 < candidates.count }
    var displayCandidates: [PinyinCandidate] { candidates.isEmpty && composing ? staleCandidates : candidates }
    var isStale: Bool { candidates.isEmpty && !staleCandidates.isEmpty && composing }

    mutating func setSecure(_ value: Bool) {
        if secure != value { clear(); secure = value }
    }

    mutating func setFieldForcesEnglish(_ value: Bool, resetManualOverride: Bool = true) {
        let wasEnabled = enabled
        fieldForcesEnglish = value
        if !value || resetManualOverride {
            fieldLanguageOverride = nil
        }
        if wasEnabled != enabled {
            clear()
        }
    }

    // Seeds cursor-context association when idle (not composing) without altering raw/stack.
    // Returns true if the association context changed and a new assoc query should be issued.
    @discardableResult
    mutating func setContextPrevious(_ value: String) -> Bool {
        guard enabled, !composing else { return false }
        if recent == value && (!value.isEmpty || candidates.isEmpty) {
            return false
        }
        recent = value
        lastCommit = nil
        staleCandidates = []
        invalidate(preserveStale: false)
        return true
    }

    private mutating func invalidate(preserveStale: Bool = true) {
        generation += 1
        if preserveStale && composing && !candidates.isEmpty {
            staleCandidates = candidates
        } else if !preserveStale || !composing {
            staleCandidates = []
        }
        candidates = []
        page = 0
    }

    private mutating func clear(_ last: String = "") {
        stack = []
        raw = ""
        cursorOffset = 0
        recent = last
        undo = false
        voice = false
        staleCandidates = []
        invalidate(preserveStale: false)
    }

    mutating func receive(_ values: [PinyinCandidate], generation token: Int) {
        guard enabled, generation == token else { return }
        candidates = values.filter { value in
            guard value.generation == token else { return false }
            return composing ? value.consumed > 0 && value.consumed <= raw.count : value.consumed == 0
        }
        staleCandidates = []
        page = 0
    }

    @discardableResult
    mutating func injectAICandidate(_ text: String, generation token: Int, raw expectedRaw: String) -> Bool {
        guard enabled, composing, isCursorAtEnd,
              generation == token, raw == expectedRaw else {
            return false
        }
        guard let updated = AIPredictController.injectAICandidate(
            text,
            raw: raw,
            generation: token,
            into: candidates
        ) else {
            return false
        }
        candidates = updated
        return true
    }

    mutating func beginVoice(commit: (String) -> Bool) -> Bool {
        guard !secure, !composing || commit(rawPreedit) else { return false }
        lastCommit = nil
        clear()
        voice = true
        return true
    }

    private mutating func choose(_ value: PinyinCandidate) -> [Action] {
        let wasComposing = composing
        let prevContext = recent
        let oldCursor = cursorOffset
        let consumed = min(value.consumed, raw.count)
        let keys = String(raw.prefix(consumed))
        raw.removeFirst(consumed)
        if raw.isEmpty {
            let fullKeys = stack.map(\.keys).joined() + keys
            let text = selected + value.text
            lastCommit = CommittedWord(
                text: text,
                keys: fullKeys,
                previous: prevContext,
                isAssociation: !wasComposing
            )
            clear(value.last.isEmpty ? value.text : value.last)
            return [.insert(text)]
        }
        if oldCursor >= consumed + raw.count || oldCursor <= consumed {
            cursorOffset = raw.count
        } else {
            cursorOffset = max(0, oldCursor - consumed)
        }
        lastCommit = nil
        stack.append(Segment(text: value.text, keys: keys, last: value.last))
        undo = true
        invalidate(preserveStale: true)
        return []
    }

    mutating func send(_ event: Event) -> [Action] {
        lastCommit = nil
        if event == .reset { clear(); return [] }
        guard !voice else { return [] }
        switch event {
        case .page(let delta):
            page = min(max(0, page + delta), max(0, (candidates.count - 1) / 5))
        case .pick(let index):
            if visible.indices.contains(index) { return choose(visible[index]) }
        case .pickCandidate(let index):
            if candidates.indices.contains(index) { return choose(candidates[index]) }
        case .delete:
            guard composing else { clear(); return [.delete] }
            if (undo || raw.isEmpty), let segment = stack.popLast() {
                raw = segment.keys + raw
                cursorOffset = raw.count
                undo = !stack.isEmpty
            } else if cursorOffset == 0 {
                return []
            } else if !raw.isEmpty {
                let clamped = min(cursorOffset, raw.count)
                if clamped == raw.count {
                    raw.removeLast()
                } else {
                    let delIdx = raw.index(raw.startIndex, offsetBy: clamped - 1)
                    raw.remove(at: delIdx)
                }
                cursorOffset = clamped - 1
                undo = false
            }
            if !composing { clear() } else { invalidate(preserveStale: true) }
        case .space, .enter:
            if event == .space && composing, let first = visible.first ?? candidates.first { return choose(first) }
            let text = composing ? rawPreedit : (event == .space ? " " : "\n")
            clear()
            return [.insert(text)]
        case .type(let text) where enabled && text.utf8.count == 1 && (text.first?.isLowercase == true || (composing && text.first?.isLetter == true) || (text == "'" && !raw.isEmpty)):
            guard raw.count + stack.reduce(0, { $0 + $1.keys.count }) < 64 else { return [.limit] }
            let lowered = text.lowercased()
            if cursorOffset >= raw.count {
                raw += lowered
            } else {
                let insertIdx = raw.index(raw.startIndex, offsetBy: cursorOffset)
                raw.insert(contentsOf: lowered, at: insertIdx)
            }
            cursorOffset = min(raw.count, cursorOffset + lowered.count)
            undo = false
            invalidate(preserveStale: true)
        case .toggle, .numbers, .type:
            var output = ""
            var commitLast = ""
            if composing {
                let best = candidates.first { $0.consumed == raw.count && !$0.last.isEmpty }
                let resolved = best?.text ?? raw
                output = selected + resolved
                if let best {
                    let fullKeys = stack.map(\.keys).joined() + raw
                    lastCommit = CommittedWord(text: output, keys: fullKeys, previous: recent, isAssociation: false)
                    commitLast = best.last
                }
            }
            if case .type(let text) = event {
                output += text
                commitLast = ""
            }
            if event == .toggle && !secure {
                if fieldForcesEnglish {
                    fieldLanguageOverride = !effectiveChinese
                } else {
                    chinese.toggle()
                }
            }
            clear(commitLast)
            return output.isEmpty ? [] : [.insert(output)]
        case .reset: break
        }
        return []
    }
}

enum UserLexiconBridge {
    // Merges locally learned words (exact full pinyin, short initials, and prefix completions)
    // for `raw` into full-consumption candidates and smoothly boosts user-preferred words via
    // UserLexiconStore.boostCandidates without disturbing partial-consumption prefix candidates
    // or leaking into secure fields.
    static func apply(
        store: UserLexiconStore,
        raw: String,
        candidates: [PinyinCandidate],
        generation: Int,
        secure: Bool = false
    ) -> [PinyinCandidate] {
        guard !secure, !raw.isEmpty else { return candidates }
        let matches = store.learnedMatches(forPinyin: raw, limit: 6)
        guard !matches.isEmpty else { return candidates }

        let rawLen = raw.count
        var full = [PinyinCandidate]()
        var partial = [PinyinCandidate]()
        full.reserveCapacity(candidates.count + matches.count)
        for item in candidates {
            if item.consumed == rawLen {
                full.append(item)
            } else {
                partial.append(item)
            }
        }

        let isRawFallbackOnly = full.count == 1 && full[0].text == raw
        var existingTexts = Set<String>(minimumCapacity: full.count)
        var scored = [(candidate: PinyinCandidate, baseScore: Int, order: Int)]()
        scored.reserveCapacity(full.count + matches.count)

        for (index, item) in full.enumerated() {
            guard existingTexts.insert(item.text).inserted else { continue }
            let baseScore = isRawFallbackOnly ? 0 : (1000 - index * 12)
            scored.append((item, baseScore, scored.count))
        }

        var injectedExact = 0
        var injectedShort = 0
        var injectedPrefix = 0
        for match in matches where existingTexts.insert(match.text).inserted {
            let item = PinyinCandidate(text: match.text, consumed: rawLen, last: match.text, generation: generation)
            let baseScore: Int
            switch match.kind {
            case .exact:
                baseScore = 1000 - 16 - injectedExact * 8
                injectedExact += 1
            case .short:
                baseScore = isRawFallbackOnly ? (100 - injectedShort * 8) : (940 - injectedShort * 8)
                injectedShort += 1
            case .prefix:
                baseScore = isRawFallbackOnly ? (50 - injectedPrefix * 8) : (860 - injectedPrefix * 8)
                injectedPrefix += 1
            }
            scored.append((item, baseScore, scored.count))
        }

        let boosted = store.boostCandidates(
            pinyin: raw,
            base: scored.map { (text: $0.candidate.text, score: $0.baseScore) }
        )
        let ranked = zip(scored, boosted)
            .sorted { lhs, rhs in
                if lhs.1.score != rhs.1.score { return lhs.1.score > rhs.1.score }
                return lhs.0.order < rhs.0.order
            }
            .map { $0.0.candidate }

        return ranked + partial
    }
}
