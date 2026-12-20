import UIKit

private final class CandidateButton: UIButton {
    let pill = UIView()
    let textLabel = UILabel()
    let iconView = UIImageView()
    var isPrimary = false { didSet { updateAppearance() } }
    var horizontalInset: CGFloat = 6

    override init(frame: CGRect) {
        super.init(frame: frame)
        pill.isUserInteractionEnabled = false
        pill.layer.cornerRadius = 7
        pill.layer.cornerCurve = .continuous
        addSubview(pill)

        textLabel.isUserInteractionEnabled = false
        textLabel.textAlignment = .center
        textLabel.textColor = Palette.primary
        textLabel.font = .systemFont(ofSize: 17, weight: .regular)
        textLabel.adjustsFontSizeToFitWidth = true
        textLabel.minimumScaleFactor = 0.72
        textLabel.lineBreakMode = .byTruncatingTail
        addSubview(textLabel)

        iconView.isUserInteractionEnabled = false
        iconView.contentMode = .center
        addSubview(iconView)
    }

    required init?(coder: NSCoder) { fatalError() }

    var text: String? {
        get { textLabel.text }
        set {
            textLabel.text = newValue
            textLabel.isHidden = newValue == nil
        }
    }

    override var isHighlighted: Bool {
        didSet { updateAppearance() }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let vInset: CGFloat = bounds.height > 40 ? 6 : (bounds.height < 30 ? 1.5 : 3)
        let hInset: CGFloat = iconView.image != nil ? 2 : 3
        pill.frame = bounds.insetBy(dx: hInset, dy: vInset)
        textLabel.frame = bounds.insetBy(dx: horizontalInset, dy: 0)
        iconView.frame = bounds
    }

    func idealWidth(minimum: CGFloat) -> CGFloat {
        guard let text, !text.isEmpty else { return minimum }
        let measured = (text as NSString).size(withAttributes: [.font: textLabel.font as Any]).width
        return max(minimum, ceil(measured) + horizontalInset * 2 + 6)
    }

    func updateAppearance() {
        if isHighlighted && isEnabled {
            pill.backgroundColor = Palette.candidatePressed
        } else if isPrimary {
            pill.backgroundColor = Palette.candidatePrimary
        } else {
            pill.backgroundColor = .clear
        }
    }
}

final class CandidateBar: UIView {
    var send: ((PinyinSession.Event) -> Void)?
    private let composition = UILabel()
    private let prevButton = CandidateButton()
    private let nextButton = CandidateButton()
    private let slots = (0..<5).map { _ in CandidateButton() }
    private let dividers = (0..<4).map { _ in UIView() }
    private let bottomHairline = UIView()
    private let feedback = UISelectionFeedbackGenerator()
    private let punctuation = ["，", "。", "？", "！", "、"]
    private var slotEvents = [PinyinSession.Event?](repeating: nil, count: 5)
    private var prevEvent: PinyinSession.Event?
    private var nextEvent: PinyinSession.Event?
    private var isComposing = false
    private var isIdlePunctuation = true
    private var activeCount = 0
    private var showsPagers = false
    private var isCompactLayout = false
    private var lastSelected = ""
    private var lastRaw = ""
    private var lastLimit = false

    override init(frame: CGRect) {
        super.init(frame: frame)
        composition.isHidden = true
        addSubview(composition)

        let chevronConfig = UIImage.SymbolConfiguration(pointSize: 13, weight: .semibold)
        prevButton.iconView.image = UIImage(systemName: "chevron.left", withConfiguration: chevronConfig)
        prevButton.accessibilityLabel = "上一页"
        prevButton.addAction(UIAction { [weak self] _ in
            guard let self, let event = self.prevEvent else { return }
            self.feedback.selectionChanged()
            self.send?(event)
        }, for: .touchUpInside)
        addSubview(prevButton)

        nextButton.iconView.image = UIImage(systemName: "chevron.right", withConfiguration: chevronConfig)
        nextButton.accessibilityLabel = "下一页"
        nextButton.addAction(UIAction { [weak self] _ in
            guard let self, let event = self.nextEvent else { return }
            self.feedback.selectionChanged()
            self.send?(event)
        }, for: .touchUpInside)
        addSubview(nextButton)

        for (index, button) in slots.enumerated() {
            button.addAction(UIAction { [weak self] _ in
                guard let self, let event = self.slotEvents[index] else { return }
                self.feedback.selectionChanged()
                self.send?(event)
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

        let compact = height < 44
        if compact != isCompactLayout {
            isCompactLayout = compact
            refreshTypography()
        }
        let top: CGFloat = isComposing ? (compact ? 14 : 16) : 0
        composition.frame = CGRect(x: 10, y: 0, width: max(0, width - 20), height: top)

        let rowY = top
        let rowH = max(0, height - top)
        let hairline = 1 / max(traitCollection.displayScale, 2)
        bottomHairline.frame = CGRect(x: 6, y: height - hairline, width: max(0, width - 12), height: hairline)

        let pagerW: CGFloat = showsPagers ? 34 : 0
        let outerInset: CGFloat = showsPagers ? 0 : 6
        prevButton.isHidden = !showsPagers
        nextButton.isHidden = !showsPagers
        prevButton.frame = CGRect(x: 0, y: rowY, width: pagerW, height: rowH)
        nextButton.frame = CGRect(x: width - pagerW, y: rowY, width: pagerW, height: rowH)

        let startX = showsPagers ? pagerW : outerInset
        let available = max(0, width - startX * 2)
        let count = activeCount

        var widths = [CGFloat](repeating: 0, count: 5)
        if count > 0, available > 0 {
            if isIdlePunctuation {
                let each = available / CGFloat(count)
                for i in 0..<count { widths[i] = each }
            } else {
                let minSlot = min(44, available / CGFloat(max(count, 1)))
                let baseSlot = available / 5
                var ideals = (0..<count).map { slots[$0].idealWidth(minimum: count < 5 ? max(minSlot, baseSlot) : minSlot) }
                let total = ideals.reduce(0, +)
                if count == 5 {
                    if total <= available {
                        let extra = (available - total) / 5
                        ideals = ideals.map { $0 + extra }
                    } else {
                        let minTotal = minSlot * 5
                        let flexible = max(0, available - minTotal)
                        let excess = ideals.map { max(0, $0 - minSlot) }
                        let excessSum = excess.reduce(0, +)
                        if excessSum > 0 {
                            ideals = excess.map { minSlot + flexible * ($0 / excessSum) }
                        } else {
                            ideals = [CGFloat](repeating: available / 5, count: 5)
                        }
                    }
                } else if total > available {
                    let minTotal = minSlot * CGFloat(count)
                    let flexible = max(0, available - minTotal)
                    let excess = ideals.map { max(0, $0 - minSlot) }
                    let excessSum = excess.reduce(0, +)
                    if excessSum > 0 {
                        ideals = excess.map { minSlot + flexible * ($0 / excessSum) }
                    } else {
                        ideals = [CGFloat](repeating: available / CGFloat(count), count: count)
                    }
                }
                for i in 0..<count { widths[i] = ideals[i] }
            }
        }

        var x = startX
        let dividerH: CGFloat = isComposing ? (compact ? 13 : 16) : (compact ? 15 : 18)
        let dividerY = rowY + (rowH - dividerH) / 2
        for i in 0..<5 {
            let w = widths[i]
            slots[i].isHidden = w <= 0
            slots[i].frame = CGRect(x: x, y: rowY, width: w, height: rowH)
            x += w
            if i < 4 {
                let showDivider = i + 1 < count && !(isComposing && i == 0)
                dividers[i].isHidden = !showDivider
                dividers[i].frame = CGRect(x: x - hairline / 2, y: dividerY, width: hairline, height: dividerH)
            }
        }
    }

    func show(_ session: PinyinSession, limit: Bool) {
        isComposing = session.composing
        lastSelected = session.selected
        lastRaw = session.raw
        lastLimit = limit
        composition.isHidden = !isComposing
        if isComposing {
            composition.attributedText = Self.preeditText(selected: lastSelected, raw: lastRaw, limit: lastLimit, compact: isCompactLayout)
        } else {
            composition.attributedText = nil
        }

        let idle = !session.composing && session.candidates.isEmpty
        isIdlePunctuation = idle
        let titles = idle ? punctuation : session.visible.map { $0.text }
        activeCount = min(titles.count, 5)

        let hasPrev = !idle && session.page > 0
        let hasNext = !idle && session.more
        showsPagers = hasPrev || hasNext
        prevEvent = hasPrev ? .page(-1) : nil
        nextEvent = hasNext ? .page(1) : nil
        prevButton.isEnabled = hasPrev
        nextButton.isEnabled = hasNext
        prevButton.iconView.tintColor = hasPrev ? Palette.primary : Palette.secondary
        nextButton.iconView.tintColor = hasNext ? Palette.primary : Palette.secondary
        prevButton.alpha = hasPrev ? 0.85 : 0.24
        nextButton.alpha = hasNext ? 0.85 : 0.24

        for i in 0..<5 {
            let button = slots[i]
            if i < activeCount {
                let title = titles[i]
                let primary = session.composing && i == 0
                button.text = title
                button.isPrimary = primary
                button.accessibilityLabel = title
                slotEvents[i] = idle ? .type(title) : .pick(i)
                button.isEnabled = true
            } else {
                button.text = nil
                button.isPrimary = false
                button.accessibilityLabel = nil
                slotEvents[i] = nil
                button.isEnabled = false
            }
        }
        refreshTypography()
        setNeedsLayout()
    }

    private func refreshTypography() {
        if isComposing {
            composition.attributedText = Self.preeditText(selected: lastSelected, raw: lastRaw, limit: lastLimit, compact: isCompactLayout)
        }
        let size: CGFloat = isCompactLayout ? (isIdlePunctuation ? 16 : 15.5) : (isIdlePunctuation ? 18 : 17)
        for i in 0..<activeCount {
            let primary = isComposing && i == 0
            slots[i].textLabel.font = .systemFont(ofSize: size, weight: primary ? .semibold : .regular)
        }
    }

    private static func preeditText(selected: String, raw: String, limit: Bool, compact: Bool) -> NSAttributedString {
        let fontSize: CGFloat = compact ? 11.5 : 12.5
        let paragraph = NSMutableParagraphStyle()
        paragraph.lineBreakMode = .byTruncatingHead
        if limit {
            return NSAttributedString(string: "最多输入 64 个按键", attributes: [
                .font: UIFont.systemFont(ofSize: fontSize, weight: .medium),
                .foregroundColor: Palette.warning,
                .paragraphStyle: paragraph
            ])
        }
        let result = NSMutableAttributedString()
        if !selected.isEmpty {
            result.append(NSAttributedString(string: selected, attributes: [
                .font: UIFont.systemFont(ofSize: fontSize, weight: .medium),
                .foregroundColor: Palette.primary,
                .paragraphStyle: paragraph
            ]))
        }
        if !raw.isEmpty {
            result.append(NSAttributedString(string: raw, attributes: [
                .font: UIFont.systemFont(ofSize: fontSize, weight: .regular),
                .foregroundColor: Palette.secondary,
                .kern: 0.25,
                .paragraphStyle: paragraph
            ]))
        }
        return result
    }
}
