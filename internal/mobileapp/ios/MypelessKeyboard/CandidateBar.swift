import UIKit

private final class CandidateChip: UIButton {
    let pill = UIView()
    let textLabel = UILabel()
    var isPrimary = false {
        didSet {
            if oldValue != isPrimary { updateAppearance() }
        }
    }
    var isAI = false {
        didSet {
            if oldValue != isAI { updateAppearance() }
        }
    }
    var candidateIndex: Int = 0
    private var cachedText: String?
    private var cachedFontSize: CGFloat = 0
    private var cachedPrimaryWeight = false
    private var cachedIsAI = false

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
        didSet {
            if oldValue != isHighlighted { updateAppearance() }
        }
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            updateAppearance()
        }
    }

    func configure(text: String, index: Int, primary: Bool, isAI: Bool, fontSize: CGFloat) {
        candidateIndex = index
        if isPrimary != primary {
            isPrimary = primary
        }
        if self.isAI != isAI {
            self.isAI = isAI
        }
        if cachedText != text || cachedFontSize != fontSize || cachedPrimaryWeight != primary || cachedIsAI != isAI {
            cachedText = text
            cachedFontSize = fontSize
            cachedPrimaryWeight = primary
            cachedIsAI = isAI
            let font = UIFont.systemFont(ofSize: fontSize, weight: primary ? .semibold : .regular)
            if isAI {
                let sparkleFont = UIFont.systemFont(ofSize: max(12, fontSize - 2), weight: .semibold)
                let attr = NSMutableAttributedString(string: "✦ ", attributes: [
                    .font: sparkleFont,
                    .foregroundColor: Palette.blueAccent
                ])
                attr.append(NSAttributedString(string: text, attributes: [
                    .font: font,
                    .foregroundColor: Palette.primary
                ]))
                textLabel.attributedText = attr
                accessibilityLabel = "AI 候选 " + text
            } else {
                textLabel.attributedText = nil
                textLabel.font = font
                textLabel.textColor = Palette.primary
                textLabel.text = text
                accessibilityLabel = text
            }
        }
        if !isEnabled {
            isEnabled = true
        }
    }

    func updateAppearance() {
        let dark = traitCollection.userInterfaceStyle == .dark
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        if isHighlighted && isEnabled {
            pill.backgroundColor = Palette.candidatePressed
            pill.layer.borderColor = UIColor.clear.cgColor
        } else if isAI {
            // Compact accent-tinted pill for private LAN ✦ AI candidate (light: #3B82F6 8%/28%, dark: #60A5FA 14%/34%).
            pill.backgroundColor = dark
                ? UIColor(red: 96.0 / 255.0, green: 165.0 / 255.0, blue: 250.0 / 255.0, alpha: 0.14)
                : UIColor(red: 59.0 / 255.0, green: 130.0 / 255.0, blue: 246.0 / 255.0, alpha: 0.08)
            pill.layer.borderColor = (dark
                ? UIColor(red: 96.0 / 255.0, green: 165.0 / 255.0, blue: 250.0 / 255.0, alpha: 0.34)
                : UIColor(red: 59.0 / 255.0, green: 130.0 / 255.0, blue: 246.0 / 255.0, alpha: 0.28)).cgColor
        } else if isPrimary {
            pill.backgroundColor = Palette.candidatePrimary
            pill.layer.borderColor = Palette.cardBorder.resolvedColor(with: traitCollection).cgColor
        } else {
            pill.backgroundColor = .clear
            pill.layer.borderColor = UIColor.clear.cgColor
        }
        CATransaction.commit()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let vInset: CGFloat = bounds.height > 36 ? 5 : (bounds.height > 26 ? 3 : 1.5)
        let targetPill = bounds.insetBy(dx: 3, dy: vInset)
        let targetLabel = bounds.insetBy(dx: 8, dy: 0)
        if pill.frame != targetPill {
            pill.frame = targetPill
        }
        if textLabel.frame != targetLabel {
            textLabel.frame = targetLabel
        }
    }
}

// Custom scroll view that cancels touches on UIButton candidate chips as soon as a horizontal
// pan begins, so starting a drag anywhere on a candidate chip scrolls smoothly like native iOS.
final class CandidateScrollView: UIScrollView {
    override init(frame: CGRect) {
        super.init(frame: frame)
        canCancelContentTouches = true
        delaysContentTouches = false
    }

    required init?(coder: NSCoder) { fatalError() }

    override func touchesShouldCancel(in view: UIView) -> Bool {
        true
    }
}

// Dedicated expand/collapse toggle button with >=74x66pt effective touch target (via hitOutset),
// soft translucent rounded-capsule visual backing, and trailing safe margin away from iOS screen edge.
private final class CandidateExpandButton: UIButton {
    let highlightPill = UIView()
    var hitOutset = UIEdgeInsets(
        top: -CandidateBarLayoutSpec.expandHitOutsetTop,
        left: -CandidateBarLayoutSpec.expandHitOutsetLeft,
        bottom: -CandidateBarLayoutSpec.expandHitOutsetBottom,
        right: -CandidateBarLayoutSpec.expandHitOutsetRight
    )

    var capsuleFrame: CGRect {
        let vInset: CGFloat = bounds.height < 40 ? 4 : 6
        let leftInset: CGFloat = 5
        let rightInset: CGFloat = max(4, CandidateBarLayoutSpec.expandTrailingSafeInset + 2)
        return CGRect(
            x: leftInset,
            y: vInset,
            width: max(0, bounds.width - leftInset - rightInset),
            height: max(0, bounds.height - vInset * 2)
        )
    }

    override init(frame: CGRect) {
        super.init(frame: frame)
        highlightPill.isUserInteractionEnabled = false
        highlightPill.layer.cornerCurve = .continuous
        highlightPill.layer.borderWidth = 0.5
        addSubview(highlightPill)
        updateAppearance()
    }

    required init?(coder: NSCoder) { fatalError() }

    override var isHighlighted: Bool {
        didSet {
            guard oldValue != isHighlighted else { return }
            updateAppearance()
        }
    }

    override func traitCollectionDidChange(_ previous: UITraitCollection?) {
        super.traitCollectionDidChange(previous)
        if traitCollection.hasDifferentColorAppearance(comparedTo: previous) {
            updateAppearance()
        }
    }

    private func updateAppearance() {
        let dark = traitCollection.userInterfaceStyle == .dark
        let restingFill = dark
            ? UIColor.white.withAlphaComponent(0.14)
            : UIColor.white.withAlphaComponent(0.68)
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        highlightPill.backgroundColor = isHighlighted ? Palette.candidatePressed : restingFill
        highlightPill.layer.borderColor = Palette.cardBorder.resolvedColor(with: traitCollection).cgColor
        CATransaction.commit()
    }

    override func point(inside point: CGPoint, with event: UIEvent?) -> Bool {
        guard isEnabled, !isHidden, alpha > 0.01 else { return false }
        return bounds.inset(by: hitOutset).contains(point)
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let rect = capsuleFrame
        highlightPill.frame = rect
        highlightPill.layer.cornerRadius = min(13, rect.height / 2)
        sendSubviewToBack(highlightPill)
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

// Horizontal free-inertial scrolling candidate bar + fixed >=44pt right expand/collapse button.
// Zero left/right pagers; in-place chip pool reuse & zero-alpha-flicker stale retention.
final class CandidateBar: UIView {
    var send: ((PinyinSession.Event) -> Void)?
    var onToggleExpand: (() -> Void)?
    var onPreeditCursorTap: ((Int) -> Void)?

    private let composition = UILabel()
    private let preeditCursorView = UIView()
    private var preeditTapGesture: UITapGestureRecognizer?
    private var cachedPreeditPrefixWidths = [CGFloat]()
    private var preeditCursorOffset: Int?
    private let scrollClipView = UIView()
    let scrollView = CandidateScrollView()
    private let fadeLayer = CAGradientLayer()
    private let expandDivider = UIView()
    private let expandButton = CandidateExpandButton(type: .custom)
    private let expandChevron = UIImageView()
    private let feedback = UISelectionFeedbackGenerator()
    private let expandImpact = UIImpactFeedbackGenerator(style: .light)

    private var chipPool = [CandidateChip]()
    private var dividerPool = [UIView]()

    private struct WidthCacheKey: Hashable {
        let text: String
        let compact: Bool
        let primary: Bool
        let isAI: Bool
    }
    private struct RenderedCandidateKey: Equatable {
        let text: String
        let isAI: Bool
    }
    private var widthCache = [WidthCacheKey: CGFloat]()
    private static let maxWidthCacheEntries = 512

    private var candidates = [PinyinCandidate]()
    private var renderedKeys = [RenderedCandidateKey]()
    private var aiInsertedAt: TimeInterval?
    private var renderedComposing = false

    var isUserInteractingOrScrolled: Bool {
        let scrolledRight = (scrollView.contentOffset.x + scrollView.contentInset.left) > 4
        return scrollView.isTracking || scrollView.isDragging || scrollView.isDecelerating || scrolledRight
    }
    private var isComposing = false
    private var isExpanded = false
    private var isStale = false
    private var lastFreshGeneration = -1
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

        composition.isHidden = true
        composition.isUserInteractionEnabled = true
        let preeditTap = UITapGestureRecognizer(target: self, action: #selector(handlePreeditTap(_:)))
        preeditTap.cancelsTouchesInView = true
        composition.addGestureRecognizer(preeditTap)
        preeditTapGesture = preeditTap
        addSubview(composition)

        preeditCursorView.isUserInteractionEnabled = false
        preeditCursorView.backgroundColor = Palette.blueAccent
        preeditCursorView.layer.cornerRadius = 0.75
        preeditCursorView.layer.cornerCurve = .continuous
        preeditCursorView.isHidden = true
        addSubview(preeditCursorView)

        scrollClipView.backgroundColor = .clear
        scrollClipView.clipsToBounds = true
        addSubview(scrollClipView)

        scrollView.backgroundColor = .clear
        scrollView.isScrollEnabled = true
        scrollView.showsHorizontalScrollIndicator = false
        scrollView.showsVerticalScrollIndicator = false
        scrollView.alwaysBounceHorizontal = true
        scrollView.alwaysBounceVertical = false
        scrollView.scrollsToTop = false
        scrollView.canCancelContentTouches = true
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

        let chevronCfg = UIImage.SymbolConfiguration(pointSize: 17, weight: .semibold)
        expandChevron.image = UIImage(systemName: "chevron.down", withConfiguration: chevronCfg)
        expandChevron.tintColor = Palette.primary
        expandChevron.contentMode = .center
        expandChevron.isUserInteractionEnabled = false
        expandButton.addSubview(expandChevron)
        expandButton.accessibilityLabel = "展开候选面板"
        expandButton.isHidden = true
        expandButton.addAction(UIAction { [weak self] _ in
            guard let self else { return }
            UIDevice.current.playInputClick()
            self.expandImpact.impactOccurred(intensity: 0.55)
            self.expandImpact.prepare()
            self.onToggleExpand?()
        }, for: .touchUpInside)
        addSubview(expandButton)
        bringSubviewToFront(expandButton)
    }

    required init?(coder: NSCoder) { fatalError() }

    func setExpandButtonMorphProgress(visible: Bool, animated: Bool) {
        if !visible {
            expandButton.isUserInteractionEnabled = false
        }
        let targetScale: CGFloat = visible ? 1.0 : 0.78
        let targetAlpha: CGFloat = visible ? 1.0 : 0.0
        let apply = {
            self.expandButton.transform = CGAffineTransform(scaleX: targetScale, y: targetScale)
            self.expandButton.alpha = targetAlpha
            self.expandDivider.alpha = targetAlpha
        }
        if animated && !UIAccessibility.isReduceMotionEnabled {
            if visible && showExpandButton {
                expandButton.isHidden = false
                expandDivider.isHidden = false
            }
            UIView.animate(
                withDuration: 0.22,
                delay: 0,
                usingSpringWithDamping: 0.86,
                initialSpringVelocity: 0,
                options: [.beginFromCurrentState, .allowUserInteraction],
                animations: apply
            ) { _ in
                if visible && self.showExpandButton {
                    self.expandButton.isUserInteractionEnabled = true
                }
            }
        } else {
            expandButton.layer.removeAllAnimations()
            expandDivider.layer.removeAllAnimations()
            apply()
            expandButton.isUserInteractionEnabled = visible && showExpandButton
        }
    }

    func hitTestExpandButton(at point: CGPoint, with event: UIEvent?) -> UIView? {
        guard !isHidden, isUserInteractionEnabled, alpha > 0.01 else { return nil }
        guard !expandButton.isHidden, expandButton.isUserInteractionEnabled, expandButton.alpha > 0.01 else { return nil }
        let local = convert(point, to: expandButton)
        if expandButton.point(inside: local, with: event) {
            return expandButton
        }
        return nil
    }

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        guard !isHidden, isUserInteractionEnabled, alpha > 0.01 else { return nil }
        // Prioritize expand/collapse toggle button (including its expanded hitOutset) so
        // scrollClipView or fade edge can never steal taps meant for the right button.
        if let hit = hitTestExpandButton(at: point, with: event) {
            return hit
        }
        return super.hitTest(point, with: event)
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window != nil {
            expandImpact.prepare()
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

    func show(_ session: PinyinSession, limit: Bool, expanded: Bool, showInlinePreedit: Bool = false, preeditCursorOffset: Int? = nil) {
        let prevComposing = isComposing
        let prevPreedit = showsPreeditStrip
        let prevCursorOffset = self.preeditCursorOffset
        isComposing = session.composing
        isStale = session.isStale
        lastSelected = session.selected
        lastRaw = session.raw
        lastLimit = limit
        self.showInlinePreedit = showInlinePreedit
        self.preeditCursorOffset = session.composing ? (preeditCursorOffset ?? session.fullDisplayCursorOffset()) : nil

        let list = session.displayCandidates
        let freshResult = !isStale && (lastFreshGeneration != session.generation)
        if freshResult {
            lastFreshGeneration = session.generation
        }

        if isExpanded != expanded {
            setExpanded(expanded, animated: true)
        }

        if composition.isHidden != !showsCompositionLabel { composition.isHidden = !showsCompositionLabel }
        if scrollClipView.isHidden != isExpanded { scrollClipView.isHidden = isExpanded }
        // Keep full opacity during async decode — never strobe alpha on every keystroke.
        if scrollView.alpha != 1.0 { scrollView.alpha = 1.0 }

        refreshPreedit()
        if prevCursorOffset != self.preeditCursorOffset || prevPreedit != showsPreeditStrip {
            updatePreeditCursor()
        }

        let prevRenderedKeys = renderedKeys
        let chipsChanged = candidatesChanged(list) || isComposing != renderedComposing || prevPreedit != showsPreeditStrip || prevComposing != isComposing
        let newSlot2AI: Bool = {
            guard isComposing, list.count > 1, list[1].isAI else { return false }
            if prevRenderedKeys.count > 1 && prevRenderedKeys[1].isAI && prevRenderedKeys[1].text == list[1].text {
                return false
            }
            return true
        }()
        if !isComposing || !list.contains(where: \.isAI) {
            aiInsertedAt = nil
        } else if newSlot2AI {
            aiInsertedAt = ProcessInfo.processInfo.systemUptime
        }

        candidates = list
        if chipsChanged {
            renderedKeys = list.map { RenderedCandidateKey(text: $0.text, isAI: $0.isAI) }
            renderedComposing = isComposing
            UIView.performWithoutAnimation {
                rebuildChips()
                setNeedsLayout()
                let originX = -scrollView.contentInset.left
                if freshResult && abs(scrollView.contentOffset.x - originX) > 0.5 {
                    layoutIfNeeded()
                    scrollView.setContentOffset(CGPoint(x: originX, y: 0), animated: false)
                }
            }
            if newSlot2AI && chipPool.count > 1 {
                let aiChip = chipPool[1]
                if !UIAccessibility.isReduceMotionEnabled {
                    aiChip.layer.removeAllAnimations()
                    aiChip.alpha = 0
                    UIView.animate(withDuration: 0.16, delay: 0, options: [.beginFromCurrentState, .curveEaseOut, .allowUserInteraction]) {
                        aiChip.alpha = 1
                    }
                } else {
                    aiChip.alpha = 1
                }
            }
        } else if freshResult && !list.isEmpty {
            let originX = -scrollView.contentInset.left
            if abs(scrollView.contentOffset.x - originX) > 0.5 {
                UIView.performWithoutAnimation {
                    scrollView.setContentOffset(CGPoint(x: originX, y: 0), animated: false)
                }
            }
        }
    }

    private func candidatesChanged(_ list: [PinyinCandidate]) -> Bool {
        guard list.count == renderedKeys.count else { return true }
        for i in 0..<list.count {
            if list[i].text != renderedKeys[i].text || list[i].isAI != renderedKeys[i].isAI {
                return true
            }
        }
        return false
    }

    private func borrowChip(at index: Int) -> CandidateChip {
        while chipPool.count <= index {
            let chip = CandidateChip()
            chip.addAction(UIAction { [weak self, weak chip] _ in
                guard let self, let chip, !self.isStale else { return }
                if chip.isAI && AIPredictController.isWithinMistapGuard(
                    insertedAt: self.aiInsertedAt,
                    now: ProcessInfo.processInfo.systemUptime
                ) {
                    return
                }
                self.feedback.selectionChanged()
                self.send?(.pickCandidate(chip.candidateIndex))
            }, for: .touchUpInside)
            scrollView.addSubview(chip)
            chipPool.append(chip)
        }
        let chip = chipPool[index]
        if chip.isHidden { chip.isHidden = false }
        if chip.alpha != 1.0 { chip.alpha = 1.0 }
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
        if line.isHidden { line.isHidden = false }
        return line
    }

    private func rebuildChips() {
        let size: CGFloat = isCompactLayout ? 15.5 : 17
        for (i, item) in candidates.enumerated() {
            let chip = borrowChip(at: i)
            let primary = isComposing && i == 0
            chip.configure(text: item.text, index: i, primary: primary, isAI: item.isAI, fontSize: size)
        }
        for i in candidates.count..<chipPool.count {
            if !chipPool[i].isHidden {
                chipPool[i].isHidden = true
            }
        }
    }

    private func refreshPreedit() {
        preeditTapGesture?.isEnabled = showsPreeditStrip && !lastLimit && onPreeditCursorTap != nil
        guard showsCompositionLabel else {
            if composition.attributedText != nil { composition.attributedText = nil }
            cachedPreeditPrefixWidths.removeAll(keepingCapacity: true)
            preeditCursorView.isHidden = true
            return
        }
        let attr = Self.preeditText(
            selected: lastSelected,
            raw: lastRaw,
            limit: lastLimit,
            expanded: isExpanded,
            compact: isCompactLayout
        )
        composition.attributedText = attr
        if showsPreeditStrip && !lastLimit {
            cachedPreeditPrefixWidths = Self.measurePrefixWidths(attr: attr)
        } else {
            cachedPreeditPrefixWidths.removeAll(keepingCapacity: true)
        }
        updatePreeditCursor()
    }

    private func updatePreeditCursor() {
        guard showsPreeditStrip, isComposing, !lastLimit,
              let cursorOffset = preeditCursorOffset,
              !cachedPreeditPrefixWidths.isEmpty,
              composition.bounds.height > 0 else {
            preeditCursorView.isHidden = true
            return
        }
        let clamped = min(max(0, cursorOffset), cachedPreeditPrefixWidths.count - 1)
        let prefixW = cachedPreeditPrefixWidths[clamped]
        let cursorW: CGFloat = 1.5
        let cursorH: CGFloat = min(composition.bounds.height, isCompactLayout ? 10.5 : 12.0)
        let x = composition.frame.minX + min(prefixW, max(0, composition.bounds.width - cursorW))
        let y = composition.frame.midY - cursorH / 2
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        preeditCursorView.frame = CGRect(x: x, y: y, width: cursorW, height: cursorH)
        preeditCursorView.isHidden = false
        bringSubviewToFront(preeditCursorView)
        CATransaction.commit()
    }

    @objc private func handlePreeditTap(_ gesture: UITapGestureRecognizer) {
        guard gesture.state == .ended,
              showsPreeditStrip, isComposing, !lastLimit,
              !cachedPreeditPrefixWidths.isEmpty else { return }
        let tapX = max(0, gesture.location(in: composition).x)
        var bestIndex = 0
        var bestDist = CGFloat.greatestFiniteMagnitude
        for (i, w) in cachedPreeditPrefixWidths.enumerated() {
            let d = abs(tapX - w)
            if d < bestDist {
                bestDist = d
                bestIndex = i
            }
        }
        feedback.selectionChanged()
        feedback.prepare()
        onPreeditCursorTap?(bestIndex)
    }

    private static func measurePrefixWidths(attr: NSAttributedString) -> [CGFloat] {
        let str = attr.string
        var widths = [CGFloat]()
        widths.reserveCapacity(str.count + 1)
        widths.append(0)
        guard !str.isEmpty else { return widths }
        var idx = str.startIndex
        while idx < str.endIndex {
            idx = str.index(after: idx)
            let utf16Len = str.utf16.distance(from: str.startIndex, to: idx)
            let sub = attr.attributedSubstring(from: NSRange(location: 0, length: utf16Len))
            widths.append(sub.size().width)
        }
        return widths
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = bounds.width
        let height = bounds.height
        guard width > 0, height > 0 else { return }

        let compact = height < 40
        if compact != isCompactLayout {
            isCompactLayout = compact
            widthCache.removeAll(keepingCapacity: true)
            refreshPreedit()
            rebuildChips()
        }

        CATransaction.begin()
        CATransaction.setDisableActions(true)
        defer { CATransaction.commit() }

        let hairline = 1 / max(traitCollection.displayScale, 2)
        // Left persistent anchor is owned by TopStripView (zero jump across modes).
        let leftBackW: CGFloat = 0

        // Measure total chip widths to determine overflow & expand button visibility
        let size: CGFloat = compact ? 15.5 : 17
        let chipMinW: CGFloat = showsPreeditStrip ? 44 : 48
        let chipPadW: CGFloat = showsPreeditStrip ? 24 : 28
        var chipWidths = [CGFloat]()
        chipWidths.reserveCapacity(candidates.count)
        var totalChipW: CGFloat = 0
        for (i, item) in candidates.enumerated() {
            let primary = isComposing && i == 0
            let key = WidthCacheKey(text: item.text, compact: compact, primary: primary, isAI: item.isAI)
            let w: CGFloat
            if let cached = widthCache[key] {
                w = cached
            } else {
                let font = UIFont.systemFont(ofSize: size, weight: primary ? .semibold : .regular)
                let displayText = item.isAI ? ("✦ " + item.text) : item.text
                let textW = ceil((displayText as NSString).size(withAttributes: [.font: font]).width)
                let measured = max(chipMinW, textW + chipPadW)
                if widthCache.count >= Self.maxWidthCacheEntries {
                    widthCache.removeAll(keepingCapacity: true)
                }
                widthCache[key] = measured
                w = measured
            }
            chipWidths.append(w)
            totalChipW += w
        }

        let geom = CandidateBarLayoutSpec.compute(
            barWidth: width,
            barHeight: height,
            leftBackWidth: leftBackW,
            isComposing: isComposing,
            isExpanded: isExpanded,
            candidateCount: candidates.count,
            totalChipWidth: totalChipW
        )
        showExpandButton = geom.showExpandButton

        expandButton.isHidden = !showExpandButton
        expandDivider.isHidden = !showExpandButton
        if showExpandButton {
            expandButton.frame = geom.expandButtonFrame
            let cap = expandButton.capsuleFrame
            expandChevron.bounds = CGRect(x: 0, y: 0, width: cap.width, height: cap.height)
            expandChevron.center = CGPoint(x: cap.midX, y: cap.midY)
            let divH: CGFloat = compact ? 16 : 18
            expandDivider.frame = CGRect(x: geom.expandButtonFrame.minX, y: (height - divH) / 2, width: hairline, height: divH)
            bringSubviewToFront(expandButton)
        }

        let contentLeftX = geom.scrollClipFrame.minX
        let areaW = geom.scrollClipFrame.width
        let rightEdge = geom.scrollClipFrame.maxX

        if isExpanded {
            composition.frame = CGRect(x: 12, y: 0, width: max(0, rightEdge - 16), height: height)
            preeditCursorView.isHidden = true
            return
        }

        let preeditY: CGFloat = compact ? 0.5 : 1
        let preeditH: CGFloat = showsPreeditStrip ? (compact ? 11.5 : 13) : 0
        if showsPreeditStrip {
            composition.frame = CGRect(x: 10, y: preeditY, width: max(0, areaW - 14), height: preeditH)
        }
        updatePreeditCursor()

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
            let targetFrame = CGRect(x: x, y: 0, width: w, height: rowH)
            if chip.frame != targetFrame {
                chip.frame = targetFrame
            }
            x += w
            if i + 1 < candidates.count && !(isComposing && i == 0) && !candidates[i].isAI && !candidates[i + 1].isAI {
                let line = borrowDivider(at: divCount)
                divCount += 1
                let lineFrame = CGRect(x: x - hairline / 2, y: divY, width: hairline, height: divH)
                if line.frame != lineFrame {
                    line.frame = lineFrame
                }
            }
        }
        for i in divCount..<dividerPool.count {
            if !dividerPool[i].isHidden {
                dividerPool[i].isHidden = true
            }
        }
        let targetContentSize = CGSize(width: x, height: rowH)
        if scrollView.contentSize != targetContentSize {
            scrollView.contentSize = targetContentSize
        }

        let fadeW: CGFloat = 16
        let showFade = !isExpanded && areaW > fadeW && (x + 8 > areaW)
        if showFade {
            let fadeStart = max(0, (areaW - fadeW) / areaW)
            fadeLayer.frame = scrollClipView.bounds
            fadeLayer.locations = [0, NSNumber(value: Double(fadeStart)), 1]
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
            let formatted = PinyinDecoder.formatPreedit(raw)
            let displayRaw = selected.isEmpty ? formatted : " " + formatted
            result.append(NSAttributedString(string: displayRaw, attributes: [
                .font: UIFont.systemFont(ofSize: fontSize, weight: expanded ? .medium : .regular),
                .foregroundColor: expanded ? Palette.primary : Palette.secondary,
                .kern: 0.25,
                .paragraphStyle: paragraph
            ]))
        }
        return result
    }
}
