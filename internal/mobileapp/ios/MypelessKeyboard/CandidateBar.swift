import UIKit

private final class CandidateChip: UIButton {
    let pill = UIView()
    let textLabel = UILabel()
    var isPrimary = false { didSet { updateAppearance() } }
    var candidateIndex: Int = 0

    override init(frame: CGRect) {
        super.init(frame: frame)
        pill.isUserInteractionEnabled = false
        pill.layer.cornerRadius = 8
        pill.layer.cornerCurve = .continuous
        pill.layer.borderWidth = 0.5
        pill.layer.borderColor = UIColor.clear.cgColor
        addSubview(pill)

        textLabel.isUserInteractionEnabled = false
        textLabel.textAlignment = .center
        textLabel.textColor = Palette.primary
        textLabel.font = .systemFont(ofSize: 17, weight: .regular)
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
        if isHighlighted && isEnabled {
            pill.backgroundColor = Palette.candidatePressed
            pill.layer.borderColor = UIColor.clear.cgColor
        } else if isPrimary {
            pill.backgroundColor = Palette.candidatePrimary
            pill.layer.borderColor = Palette.cardBorder.resolvedColor(with: traitCollection).cgColor
        } else {
            pill.backgroundColor = .clear
            pill.layer.borderColor = UIColor.clear.cgColor
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let vInset: CGFloat = bounds.height > 36 ? 5 : (bounds.height > 26 ? 3 : 1.5)
        pill.frame = bounds.insetBy(dx: 3, dy: vInset)
        textLabel.frame = bounds.insetBy(dx: 8, dy: 0)
    }
}

extension UIScrollView {
    // Disables iOS 26+ Liquid Glass automatic scroll edge effects (UIScrollEdgeEffect)
    // and safe-area inset adjustments so compact keyboard scroll views stay crisp.
    func disableKeyboardScrollEdgeEffects() {
        contentInsetAdjustmentBehavior = .never
        automaticallyAdjustsScrollIndicatorInsets = false
        insetsLayoutMarginsFromSafeArea = false
        #if compiler(>=6.2)
        if #available(iOS 26.0, *) {
            topEdgeEffect.isHidden = true
            bottomEdgeEffect.isHidden = true
            leftEdgeEffect.isHidden = true
            rightEdgeEffect.isHidden = true
        }
        #endif
    }
}

// Horizontal free-inertial scrolling candidate bar + fixed 40x44pt right expand/collapse button.
// Zero left/right pagers; supports stale candidate retention to eliminate typing flicker.
final class CandidateBar: UIView {
    var send: ((PinyinSession.Event) -> Void)?
    var onToggleExpand: (() -> Void)?
    var onBackToToolbar: (() -> Void)?

    private let backButton = UIButton(type: .system)
    private let backDivider = UIView()
    private let composition = UILabel()
    private let scrollClipView = UIView()
    private let scrollView = UIScrollView()
    private let fadeLayer = CAGradientLayer()
    private let expandDivider = UIView()
    private let expandButton = UIButton(type: .system)
    private let expandChevron = UIImageView()
    private let feedback = UISelectionFeedbackGenerator()

    private var chipPool = [CandidateChip]()
    private var dividerPool = [UIView]()

    private var candidates = [PinyinCandidate]()
    private var isComposing = false
    private var isExpanded = false
    private var isStale = false
    private var lastGeneration = -1
    private var lastSelected = ""
    private var lastRaw = ""
    private var lastLimit = false
    private var showInlinePreedit = false
    private var showExpandButton = false
    private var isCompactLayout = false
    private var expandAnimationGen = 0

    private var showsPreeditStrip: Bool {
        !isExpanded && isComposing && (showInlinePreedit || lastLimit)
    }

    private var showsCompositionLabel: Bool {
        isExpanded || showsPreeditStrip
    }

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear

        backButton.accessibilityLabel = "返回工具栏"
        backButton.isHidden = true
        backButton.addAction(UIAction { [weak self] _ in self?.onBackToToolbar?() }, for: .touchUpInside)
        addSubview(backButton)

        backDivider.isUserInteractionEnabled = false
        backDivider.backgroundColor = Palette.divider
        backDivider.isHidden = true
        addSubview(backDivider)

        composition.isHidden = true
        addSubview(composition)

        scrollClipView.backgroundColor = .clear
        scrollClipView.clipsToBounds = true
        addSubview(scrollClipView)

        scrollView.backgroundColor = .clear
        scrollView.showsHorizontalScrollIndicator = false
        scrollView.showsVerticalScrollIndicator = false
        scrollView.alwaysBounceHorizontal = true
        scrollView.alwaysBounceVertical = false
        scrollView.scrollsToTop = false
        scrollView.delaysContentTouches = false
        scrollView.disableKeyboardScrollEdgeEffects()
        if #available(iOS 17.4, *) {
            scrollView.bouncesVertically = false
        }
        scrollView.contentInset = UIEdgeInsets(top: 0, left: 4, bottom: 0, right: 16)
        scrollClipView.addSubview(scrollView)

        fadeLayer.startPoint = CGPoint(x: 0, y: 0.5)
        fadeLayer.endPoint = CGPoint(x: 1, y: 0.5)
        fadeLayer.colors = [UIColor.black.cgColor, UIColor.black.cgColor, UIColor.clear.cgColor]

        expandDivider.isUserInteractionEnabled = false
        expandDivider.backgroundColor = Palette.divider
        expandDivider.isHidden = true
        addSubview(expandDivider)

        let chevronCfg = UIImage.SymbolConfiguration(pointSize: 14, weight: .semibold)
        expandChevron.image = UIImage(systemName: "chevron.down", withConfiguration: chevronCfg)
        expandChevron.tintColor = Palette.secondary
        expandChevron.contentMode = .center
        expandChevron.isUserInteractionEnabled = false
        expandButton.addSubview(expandChevron)
        expandButton.accessibilityLabel = "展开候选面板"
        expandButton.isHidden = true
        expandButton.addAction(UIAction { [weak self] _ in
            UIDevice.current.playInputClick()
            self?.onToggleExpand?()
        }, for: .touchUpInside)
        addSubview(expandButton)

        updateBackIcon()
    }

    required init?(coder: NSCoder) { fatalError() }

    private func updateBackIcon() {
        let dark = traitCollection.userInterfaceStyle == .dark
        backButton.setImage(MypelessGlyphs.brandMark(size: isCompactLayout ? 16 : 18, dark: dark), for: .normal)
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window != nil {
            updateBackIcon()
        }
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            updateBackIcon()
        }
    }

    func setExpanded(_ expanded: Bool, animated: Bool = true) {
        if isExpanded == expanded {
            let expectedScrollHidden = isExpanded
            let expectedCompHidden = !showsCompositionLabel
            if scrollClipView.isHidden != expectedScrollHidden || composition.isHidden != expectedCompHidden {
                scrollClipView.isHidden = expectedScrollHidden
                composition.isHidden = expectedCompHidden
                setNeedsLayout()
            }
            return
        }
        isExpanded = expanded
        expandAnimationGen &+= 1
        expandButton.accessibilityLabel = expanded ? "收起候选面板" : "展开候选面板"
        scrollClipView.isHidden = expanded
        composition.isHidden = !showsCompositionLabel
        refreshPreedit()

        let rotate = {
            self.expandChevron.transform = expanded ? CGAffineTransform(rotationAngle: .pi) : .identity
        }
        if animated && !UIAccessibility.isReduceMotionEnabled {
            UIView.animate(withDuration: 0.18, delay: 0, options: [.beginFromCurrentState, .curveEaseOut], animations: rotate)
        } else {
            expandChevron.layer.removeAllAnimations()
            rotate()
        }
        setNeedsLayout()
    }

    func show(_ session: PinyinSession, limit: Bool, expanded: Bool, showInlinePreedit: Bool = false) {
        let genChanged = lastGeneration != session.generation
        lastGeneration = session.generation
        isComposing = session.composing
        isStale = session.isStale
        lastSelected = session.selected
        lastRaw = session.raw
        lastLimit = limit
        self.showInlinePreedit = showInlinePreedit
        let list = session.displayCandidates
        candidates = list

        if isExpanded != expanded {
            setExpanded(expanded, animated: true)
        }

        let showBack = !isComposing && !isExpanded
        backButton.isHidden = !showBack
        backDivider.isHidden = !showBack
        composition.isHidden = !showsCompositionLabel
        scrollClipView.isHidden = isExpanded
        scrollView.alpha = isStale ? 0.72 : 1.0

        refreshPreedit()
        rebuildChips()
        if genChanged && !isStale {
            scrollView.setContentOffset(CGPoint(x: -scrollView.contentInset.left, y: 0), animated: false)
        }
        setNeedsLayout()
    }

    private func borrowChip(at index: Int) -> CandidateChip {
        while chipPool.count <= index {
            let chip = CandidateChip()
            chip.addAction(UIAction { [weak self, weak chip] _ in
                guard let self, let chip, !self.isStale else { return }
                self.feedback.selectionChanged()
                self.send?(.pickCandidate(chip.candidateIndex))
            }, for: .touchUpInside)
            scrollView.addSubview(chip)
            chipPool.append(chip)
        }
        let chip = chipPool[index]
        chip.isHidden = false
        return chip
    }

    private func borrowDivider(at index: Int) -> UIView {
        while dividerPool.count <= index {
            let line = UIView()
            line.isUserInteractionEnabled = false
            line.backgroundColor = Palette.divider
            scrollView.addSubview(line)
            dividerPool.append(line)
        }
        let line = dividerPool[index]
        line.isHidden = false
        return line
    }

    private func rebuildChips() {
        let size: CGFloat = isCompactLayout ? 15.5 : 17
        for (i, item) in candidates.enumerated() {
            let chip = borrowChip(at: i)
            chip.candidateIndex = i
            let primary = isComposing && i == 0
            chip.isPrimary = primary
            chip.textLabel.text = item.text
            chip.textLabel.font = .systemFont(ofSize: size, weight: primary ? .semibold : .regular)
            chip.accessibilityLabel = item.text
            chip.isEnabled = true
        }
        for i in candidates.count..<chipPool.count {
            chipPool[i].isHidden = true
        }
    }

    private func refreshPreedit() {
        guard showsCompositionLabel else {
            composition.attributedText = nil
            return
        }
        composition.attributedText = Self.preeditText(
            selected: lastSelected,
            raw: lastRaw,
            limit: lastLimit,
            expanded: isExpanded,
            compact: isCompactLayout
        )
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = bounds.width
        let height = bounds.height
        guard width > 0, height > 0 else { return }

        let compact = height < 40
        if compact != isCompactLayout {
            isCompactLayout = compact
            updateBackIcon()
            refreshPreedit()
            rebuildChips()
        }

        let hairline = 1 / max(traitCollection.displayScale, 2)
        let expandW: CGFloat = 40
        let leftBackW: CGFloat = (!isComposing && !isExpanded) ? 36 : 0

        if leftBackW > 0 {
            backButton.frame = CGRect(x: 4, y: 0, width: leftBackW, height: height)
            let divH: CGFloat = compact ? 15 : 18
            backDivider.frame = CGRect(x: leftBackW + 4, y: (height - divH) / 2, width: hairline, height: divH)
        }

        // Measure total chip widths to determine overflow & expand button visibility
        let size: CGFloat = compact ? 15.5 : 17
        let chipMinW: CGFloat = showsPreeditStrip ? 44 : 48
        let chipPadW: CGFloat = showsPreeditStrip ? 24 : 28
        var chipWidths = [CGFloat]()
        chipWidths.reserveCapacity(candidates.count)
        var totalChipW: CGFloat = 0
        for (i, item) in candidates.enumerated() {
            let font = UIFont.systemFont(ofSize: size, weight: (isComposing && i == 0) ? .semibold : .regular)
            let textW = ceil((item.text as NSString).size(withAttributes: [.font: font]).width)
            let w = max(chipMinW, textW + chipPadW)
            chipWidths.append(w)
            totalChipW += w
        }

        let contentLeftX: CGFloat = leftBackW > 0 ? (leftBackW + 6) : 0
        let maxAvailWithoutExpand = max(0, width - contentLeftX)
        // Reserve expand/collapse chevron for composing & expanded modes; association mode
        // pins the persistent quick-voice button on the right without squeezing candidates.
        showExpandButton = isExpanded || (isComposing && (candidates.count > 4 || (totalChipW + 12 > maxAvailWithoutExpand)))

        expandButton.isHidden = !showExpandButton
        expandDivider.isHidden = !showExpandButton
        if showExpandButton {
            expandButton.frame = CGRect(x: width - expandW, y: 0, width: expandW, height: height)
            expandChevron.frame = expandButton.bounds
            let divH: CGFloat = compact ? 16 : 18
            expandDivider.frame = CGRect(x: width - expandW, y: (height - divH) / 2, width: hairline, height: divH)
        }

        let rightEdge = showExpandButton ? (width - expandW) : width
        let areaW = max(0, rightEdge - contentLeftX)

        if isExpanded {
            composition.frame = CGRect(x: 12, y: 0, width: max(0, rightEdge - 16), height: height)
            return
        }

        let preeditY: CGFloat = compact ? 0.5 : 1
        let preeditH: CGFloat = showsPreeditStrip ? (compact ? 11.5 : 13) : 0
        if showsPreeditStrip {
            composition.frame = CGRect(x: 10, y: preeditY, width: max(0, areaW - 14), height: preeditH)
        }

        let rowY: CGFloat = showsPreeditStrip ? (preeditY + preeditH) : 0
        let rowH = max(0, height - rowY)
        scrollClipView.frame = CGRect(x: contentLeftX, y: rowY, width: areaW, height: rowH)
        scrollView.frame = scrollClipView.bounds

        var x: CGFloat = 0
        let divH: CGFloat = showsPreeditStrip ? (compact ? 12 : 15) : (compact ? 15 : 17)
        let divY = (rowH - divH) / 2
        var divCount = 0
        for i in 0..<candidates.count {
            let w = chipWidths[i]
            let chip = chipPool[i]
            chip.frame = CGRect(x: x, y: 0, width: w, height: rowH)
            x += w
            if i + 1 < candidates.count && !(isComposing && i == 0) {
                let line = borrowDivider(at: divCount)
                divCount += 1
                line.frame = CGRect(x: x - hairline / 2, y: divY, width: hairline, height: divH)
            }
        }
        for i in divCount..<dividerPool.count {
            dividerPool[i].isHidden = true
        }
        scrollView.contentSize = CGSize(width: x, height: rowH)

        let fadeW: CGFloat = 16
        let showFade = !isExpanded && areaW > fadeW && (x + 8 > areaW)
        if showFade {
            let fadeStart = max(0, (areaW - fadeW) / areaW)
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            fadeLayer.frame = scrollClipView.bounds
            fadeLayer.locations = [0, NSNumber(value: Double(fadeStart)), 1]
            CATransaction.commit()
            scrollClipView.layer.mask = fadeLayer
        } else {
            scrollClipView.layer.mask = nil
        }
    }

    private static func preeditText(selected: String, raw: String, limit: Bool,
                                    expanded: Bool, compact: Bool) -> NSAttributedString {
        let fontSize: CGFloat = expanded ? (compact ? 14 : 15) : (compact ? 10 : 11)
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
                .font: UIFont.systemFont(ofSize: fontSize, weight: expanded ? .medium : .regular),
                .foregroundColor: expanded ? Palette.primary : Palette.secondary,
                .kern: 0.25,
                .paragraphStyle: paragraph
            ]))
        }
        return result
    }
}
