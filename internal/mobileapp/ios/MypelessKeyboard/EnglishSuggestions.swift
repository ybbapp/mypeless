import UIKit

private final class SuggestionButton: UIButton {
    let pill = UIView()
    let textLabel = UILabel()
    var hasValue = false { didSet { updateAppearance() } }

    override init(frame: CGRect) {
        super.init(frame: frame)
        pill.isUserInteractionEnabled = false
        pill.layer.cornerRadius = 9
        pill.layer.cornerCurve = .continuous
        pill.layer.borderWidth = 0.5
        pill.layer.borderColor = UIColor.clear.cgColor
        addSubview(pill)

        textLabel.isUserInteractionEnabled = false
        textLabel.textAlignment = .center
        textLabel.textColor = Palette.primary
        textLabel.font = .systemFont(ofSize: 15.5, weight: .medium)
        textLabel.adjustsFontSizeToFitWidth = true
        textLabel.minimumScaleFactor = 0.78
        textLabel.lineBreakMode = .byTruncatingTail
        addSubview(textLabel)
    }

    required init?(coder: NSCoder) { fatalError() }

    override var isHighlighted: Bool {
        didSet { updateAppearance() }
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            updateAppearance()
        }
    }

    func updateAppearance() {
        guard hasValue else {
            pill.backgroundColor = .clear
            pill.layer.borderColor = UIColor.clear.cgColor
            return
        }
        pill.backgroundColor = (isHighlighted && isEnabled) ? Palette.capsulePressed : Palette.capsuleSurface
        pill.layer.borderColor = Palette.cardBorder.resolvedColor(with: traitCollection).cgColor
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let vInset: CGFloat = bounds.height > 36 ? 5 : 3
        pill.frame = bounds.insetBy(dx: 3.5, dy: vInset)
        textLabel.frame = bounds.insetBy(dx: 8, dy: 0)
    }
}

// Embedded inside TopStripView when English mode has an active word prefix (>= 2 letters).
// Runs UITextChecker off the main thread and blends with offline base-en.pack & SupplementaryLexicon.
final class EnglishSuggestions: UIView {
    var pick: ((String, String?) -> Void)?
    var offlineSuggest: ((String) async -> [String])?
    var lexiconLookup: ((String) -> LexiconMatches)?
    var onAvailabilityChanged: ((Bool) -> Void)?

    private static let checkerQueue = DispatchQueue(label: "mypeless.ime.english.checker", qos: .userInitiated)
    private let checker = UITextChecker()
    private let buttons = (0..<3).map { _ in SuggestionButton() }
    private let dividers = (0..<2).map { _ in UIView() }
    private let feedback = UISelectionFeedbackGenerator()
    private var prefix: String?
    private var requested: String?
    private var values = [String]()
    private var revision = 0
    private var task: Task<Void, Never>?

    var hasSuggestions: Bool { !values.isEmpty }

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        for (i, button) in buttons.enumerated() {
            button.addAction(UIAction { [weak self] _ in
                guard let self, self.values.indices.contains(i) else { return }
                self.feedback.selectionChanged()
                self.pick?(self.values[i], self.prefix)
            }, for: .touchUpInside)
            addSubview(button)
        }
        for divider in dividers {
            divider.isUserInteractionEnabled = false
            divider.backgroundColor = Palette.divider
            divider.isHidden = true
            addSubview(divider)
        }
    }

    required init?(coder: NSCoder) { fatalError() }

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = bounds.width
        let height = bounds.height
        guard width > 0, height > 0 else { return }

        let hairline = 1 / max(traitCollection.displayScale, 2)
        let inset: CGFloat = 4
        let slotW = max(0, width - inset * 2) / 3
        let dividerH: CGFloat = height < 40 ? 15 : 18
        let dividerY = (height - dividerH) / 2
        for i in 0..<3 {
            let x = inset + CGFloat(i) * slotW
            buttons[i].frame = CGRect(x: x, y: 0, width: slotW, height: height)
            if i < 2 {
                dividers[i].isHidden = true
                dividers[i].frame = CGRect(x: x + slotW - hairline / 2, y: dividerY, width: hairline, height: dividerH)
            }
        }
    }

    static func wordPrefix(from before: String?) -> String? {
        guard let before, !before.isEmpty else { return nil }
        let letters = before.suffix(33).reversed().prefix { $0.isASCII && $0.isLetter }
        guard (2...32).contains(letters.count) else { return nil }
        return String(letters.reversed())
    }

    static func wordPrefix(_ proxy: UITextDocumentProxy) -> String? {
        guard proxy.isSecureTextEntry != true,
              proxy.selectedText?.isEmpty != false,
              proxy.documentContextAfterInput?.first?.isLetter != true else { return nil }
        return wordPrefix(from: proxy.documentContextBeforeInput)
    }

    static func prefix(_ proxy: UITextDocumentProxy) -> String? {
        guard proxy.autocorrectionType != .no, proxy.spellCheckingType != .no else { return nil }
        return wordPrefix(proxy)
    }

    func cancel() {
        requested = nil
        revision += 1
        task?.cancel()
        task = nil
        display([], prefix: nil)
    }

    func update(beforeInput: String?, enabled: Bool, allowSpelling: Bool = true, force: Bool = false) {
        let word = enabled ? Self.wordPrefix(from: beforeInput) : nil
        runUpdate(word: word, allowSpelling: allowSpelling, force: force)
    }

    func update(_ proxy: UITextDocumentProxy, enabled: Bool, force: Bool = false) {
        let allowSpelling = proxy.autocorrectionType != .no && proxy.spellCheckingType != .no
        let word = enabled ? Self.wordPrefix(proxy) : nil
        runUpdate(word: word, allowSpelling: allowSpelling, force: force)
    }

    private func runUpdate(word: String?, allowSpelling: Bool, force: Bool) {
        guard force || word != requested else { return }
        requested = word
        revision += 1
        task?.cancel()
        task = nil
        guard let word else {
            display([], prefix: nil)
            return
        }
        let lexMatches = lexiconLookup?(word) ?? .empty
        if !allowSpelling {
            // Even when autocorrection/spellcheck is disabled (e.g. email fields), still offer
            // explicit Text Replacement shortcuts (like "yx" -> email) without spellcheck noise.
            let shortcutOnly = LexiconMatches(
                exactReplacements: lexMatches.exactReplacements,
                prefixReplacements: lexMatches.prefixReplacements,
                supplementaryWords: []
            )
            let choices = SupplementaryLexicon.mergeEnglishSuggestions(
                word: word,
                matches: shortcutOnly,
                baseSuggestions: [],
                limit: 3
            )
            display(choices, prefix: choices.isEmpty ? nil : word)
            return
        }
        let current = revision
        let offline = offlineSuggest
        let textChecker = checker
        task = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 55_000_000)
            guard !Task.isCancelled else { return }
            let packChoices = await offline?(word) ?? []
            guard !Task.isCancelled else { return }
            let systemChoices: [String] = await withCheckedContinuation { continuation in
                Self.checkerQueue.async {
                    let range = NSRange(location: 0, length: word.utf16.count)
                    let completions = textChecker.completions(forPartialWordRange: range, in: word, language: "en_US") ?? []
                    let error = textChecker.rangeOfMisspelledWord(in: word, range: range, startingAt: 0, wrap: false, language: "en_US")
                    let guesses = error == range ? (textChecker.guesses(forWordRange: range, in: word, language: "en_US") ?? []) : []
                    var merged = [String]()
                    for item in guesses.prefix(1) + completions.prefix(4) + guesses.prefix(4) {
                        let formatted = word == word.uppercased() ? item.uppercased() :
                            word.first?.isUppercase == true ? item.prefix(1).uppercased() + item.dropFirst() : item
                        if formatted != word && !merged.contains(formatted) {
                            merged.append(formatted)
                        }
                        if merged.count == 3 { break }
                    }
                    continuation.resume(returning: merged)
                }
            }
            guard !Task.isCancelled else { return }
            let finalChoices = SupplementaryLexicon.mergeEnglishSuggestions(
                word: word,
                matches: lexMatches,
                baseSuggestions: packChoices + systemChoices,
                limit: 3
            )
            await MainActor.run { [weak self] in
                guard let self, self.revision == current else { return }
                self.display(finalChoices, prefix: finalChoices.isEmpty ? nil : word)
            }
        }
    }

    private func display(_ items: [String], prefix: String?) {
        let had = !values.isEmpty
        self.prefix = prefix
        values = items
        for (i, button) in buttons.enumerated() {
            let value = i < items.count ? items[i] : nil
            button.textLabel.text = value
            button.accessibilityLabel = value
            button.isEnabled = value != nil
            button.isUserInteractionEnabled = value != nil
            button.hasValue = value != nil
        }
        setNeedsLayout()
        let nowHas = !values.isEmpty
        if had != nowHas {
            onAvailabilityChanged?(nowHas)
        }
    }
}
