import UIKit

final class EnglishSuggestions: UIStackView {
    var pick: ((String, String?) -> Void)?
    private lazy var checker = UITextChecker()
    private var prefix: String?
    private var requested: String?
    private var values = [String]()
    private var revision = 0

    override init(frame: CGRect) {
        super.init(frame: frame)
        distribution = .fillEqually
        for i in 0..<3 {
            let button = UIButton(type: .system)
            button.tintColor = .label
            button.titleLabel?.lineBreakMode = .byTruncatingTail
            button.addAction(UIAction { [weak self] _ in
                guard let self, self.values.indices.contains(i) else { return }
                self.pick?(self.values[i], self.prefix)
            }, for: .touchUpInside)
            addArrangedSubview(button)
        }
    }

    required init(coder: NSCoder) { fatalError() }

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
        display(["，", "。", "？"], prefix: nil)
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
        for (i, view) in arrangedSubviews.enumerated() {
            (view as? UIButton)?.setTitle(i < items.count ? items[i] : nil, for: .normal)
            view.isUserInteractionEnabled = i < items.count
        }
    }
}
