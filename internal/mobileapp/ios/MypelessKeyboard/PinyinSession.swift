import Foundation

struct PinyinSession {
    enum Event: Equatable {
        case type(String), delete, space, enter, toggle, numbers, page(Int), pick(Int), pickCandidate(Int), reset
    }
    enum Action: Equatable { case insert(String), delete, limit }
    private struct Segment { let text: String, keys: String, last: String }
    private var stack = [Segment]()
    private var undo = false
    private var recent = ""
    private(set) var raw = ""
    private(set) var generation = 0
    private(set) var page = 0
    private(set) var candidates = [PinyinCandidate]()
    private(set) var staleCandidates = [PinyinCandidate]()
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
    var selected: String { stack.map { $0.text }.joined() }
    var preedit: String { selected + raw }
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

    mutating func beginVoice(commit: (String) -> Bool) -> Bool {
        guard !secure, !composing || commit(preedit) else { return false }
        clear()
        voice = true
        return true
    }

    private mutating func choose(_ value: PinyinCandidate) -> [Action] {
        let keys = String(raw.prefix(value.consumed))
        raw.removeFirst(value.consumed)
        if raw.isEmpty {
            let text = selected + value.text
            clear(value.last)
            return [.insert(text)]
        }
        stack.append(Segment(text: value.text, keys: keys, last: value.last))
        undo = true
        invalidate(preserveStale: true)
        return []
    }

    mutating func send(_ event: Event) -> [Action] {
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
                undo = !stack.isEmpty
            } else if !raw.isEmpty {
                raw.removeLast()
            }
            if !composing { clear() } else { invalidate(preserveStale: true) }
        case .space, .enter:
            if event == .space && composing, let first = visible.first ?? candidates.first { return choose(first) }
            let text = composing ? preedit : (event == .space ? " " : "\n")
            clear()
            return [.insert(text)]
        case .type(let text) where enabled && text.utf8.count == 1 && (text.first?.isLowercase == true || (composing && text.first?.isLetter == true) || (text == "'" && !raw.isEmpty)):
            guard raw.count + stack.reduce(0, { $0 + $1.keys.count }) < 64 else { return [.limit] }
            raw += text.lowercased()
            undo = false
            invalidate(preserveStale: true)
        case .toggle, .numbers, .type:
            var output = ""
            if composing {
                let best = candidates.first { $0.consumed == raw.count && !$0.last.isEmpty }
                output = selected + (best?.text ?? raw)
            }
            if case .type(let text) = event { output += text }
            if event == .toggle && !secure {
                if fieldForcesEnglish {
                    fieldLanguageOverride = !effectiveChinese
                } else {
                    chinese.toggle()
                }
            }
            clear()
            return output.isEmpty ? [] : [.insert(output)]
        case .reset: break
        }
        return []
    }
}
