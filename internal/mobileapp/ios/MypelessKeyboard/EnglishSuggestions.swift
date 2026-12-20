import UIKit

private final class SuggestionButton: UIButton {
    let pill = UIView()
    let textLabel = UILabel()

    override init(frame: CGRect) {
        super.init(frame: frame)
        pill.isUserInteractionEnabled = false
        pill.layer.cornerRadius = 7
        pill.layer.cornerCurve = .continuous
        addSubview(pill)

        textLabel.isUserInteractionEnabled = false
        textLabel.textAlignment = .center
        textLabel.textColor = Palette.primary
        textLabel.font = .systemFont(ofSize: 16, weight: .regular)
        textLabel.adjustsFontSizeToFitWidth = true
        textLabel.minimumScaleFactor = 0.78
        textLabel.lineBreakMode = .byTruncatingTail
        addSubview(textLabel)
    }

    required init?(coder: NSCoder) { fatalError() }

    override var isHighlighted: Bool {
        didSet { pill.backgroundColor = isHighlighted && isEnabled ? Palette.candidatePressed : .clear }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let vInset: CGFloat = bounds.height > 40 ? 6 : 3
        pill.frame = bounds.insetBy(dx: 4, dy: vInset)
        textLabel.frame = bounds.insetBy(dx: 8, dy: 0)
    }
}

final class EnglishSuggestions: UIView {
    var pick: ((String, String?) -> Void)?
    private lazy var checker = UITextChecker()
    private let buttons = (0..<3).map { _ in SuggestionButton() }
    private let dividers = (0..<2).map { _ in UIView() }
    private let bottomHairline = UIView()
    private let feedback = UISelectionFeedbackGenerator()
    private var prefix: String?
    private var requested: String?
    private var values = [String]()
    private var revision = 0

    override init(frame: CGRect) {
        super.init(frame: frame)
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
            addSubview(divider)
        }
        bottomHairline.isUserInteractionEnabled = false
        bottomHairline.backgroundColor = Palette.border
        addSubview(bottomHairline)
    }

    required init?(coder: NSCoder) { fatalError() }

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = bounds.width
        let height = bounds.height
        guard width > 0, height > 0 else { return }

        let hairline = 1 / max(traitCollection.displayScale, 2)
        bottomHairline.frame = CGRect(x: 6, y: height - hairline, width: max(0, width - 12), height: hairline)

        let inset: CGFloat = 6
        let slotW = max(0, width - inset * 2) / 3
        let dividerH: CGFloat = height < 44 ? 15 : 18
        let dividerY = (height - dividerH) / 2
        for i in 0..<3 {
            let x = inset + CGFloat(i) * slotW
            buttons[i].frame = CGRect(x: x, y: 0, width: slotW, height: height)
            if i < 2 {
                dividers[i].isHidden = i + 1 >= values.count
                dividers[i].frame = CGRect(x: x + slotW - hairline / 2, y: dividerY, width: hairline, height: dividerH)
            }
        }
    }

    static func prefix(_ proxy: UITextDocumentProxy) -> String? {
        guard proxy.selectedText?.isEmpty != false,
              proxy.autocorrectionType != .no, proxy.spellCheckingType != .no,
              proxy.documentContextAfterInput?.first?.isLetter != true,
              let before = proxy.documentContextBeforeInput else { return nil }
        let letters = before.suffix(33).reversed().prefix { $0.isASCII && $0.isLetter }
        guard (2...32).contains(letters.count) else { return nil }
        return String(letters.reversed())
    }

    func cancel() {
        requested = nil
        revision += 1
        display([], prefix: nil)
    }

    func update(_ proxy: UITextDocumentProxy, enabled: Bool) {
        let word = enabled ? Self.prefix(proxy) : nil
        guard word != requested || values.isEmpty else { return }
        requested = word
        revision += 1
        display([",", ".", "?"], prefix: nil)
        guard let word else { return }
        let current = revision
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.065) { [weak self] in
            guard let self, self.revision == current else { return }
            let range = NSRange(location: 0, length: word.utf16.count)
            let completions = self.checker.completions(forPartialWordRange: range, in: word, language: "en_US") ?? []
            let error = self.checker.rangeOfMisspelledWord(in: word, range: range, startingAt: 0, wrap: false, language: "en_US")
            let guesses = error == range ? self.checker.guesses(forWordRange: range, in: word, language: "en_US") ?? [] : []
            var choices = [String]()
            for item in guesses.prefix(1) + completions.prefix(4) + guesses.prefix(4) {
                let value = word == word.uppercased() ? item.uppercased() :
                    word.first?.isUppercase == true ? item.prefix(1).uppercased() + item.dropFirst() : item
                if value != word && !choices.contains(value) { choices.append(value) }
                if choices.count == 3 { break }
            }
            if !choices.isEmpty { self.display(choices, prefix: word) }
        }
    }

    private func display(_ items: [String], prefix: String?) {
        self.prefix = prefix
        values = items
        for (i, button) in buttons.enumerated() {
            let value = i < items.count ? items[i] : nil
            button.textLabel.text = value
            button.accessibilityLabel = value
            button.isEnabled = value != nil
            button.isUserInteractionEnabled = value != nil
        }
        setNeedsLayout()
    }
}
